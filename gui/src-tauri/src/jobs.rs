// Running the core: syncs, scans and the small questions the app asks it.
use std::collections::BTreeMap;
use std::fs::{self, File, OpenOptions};
use std::io::{BufRead, BufReader, Read, Write};
use std::path::{Path, PathBuf};
use std::process::{Child, ChildStdin, Command, Stdio};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use serde::Deserialize;
use tauri::ipc::Channel;
use tauri::{AppHandle, Emitter, Manager, State};

use crate::system::{browse_path, is_stamp, logs_dir, quiet, thumbs_dir, tool_path};

#[derive(Default)]
pub struct Jobs {
    /// The sync or stitch under way, and the id that says which one it is.
    job: Mutex<Option<Child>>,
    /// Set from just before a run starts until its last line has been passed on.
    busy: Mutex<bool>,
    scan: Mutex<Option<Child>>,
    /// The standard input of a download of maps: it stops when that closes, also when the app goes.
    maps: Mutex<Option<ChildStdin>>,
}

impl Jobs {
    pub fn running(&self) -> bool {
        *self.busy.lock().unwrap()
    }

    /// Stops the run and returns once it has ended.
    pub fn stop_and_wait(&self) {
        let child = self.job.lock().unwrap().take();
        if let Some(c) = child {
            stop_child(c, STOP_GRACE);
        }
    }
}

/// The settings a run or a scan depends on.
#[derive(Deserialize, Clone)]
pub struct Opts {
    output: String,
    /// Empty: a folder inside the output folder.
    chunks: String,
    cameras: String,
    audio: bool,
    clean: bool,
    combined: bool,
    primary: String,
    secondary: String,
    tertiary: String,
    vr360: bool,
    vr_view: String,
    vr_quality: String,
    extras_codec: String,
    vertical: bool,
    vertical_pos: String,
    all_first: bool,
    extras_last: bool,
    newest_first: bool,
    at_risk_first: bool,
    trips: bool,
    map_streets: bool,
    map_style: String,
    limit_speed: bool,
    /// Empty: the core finds the comma.
    comma_address: String,
    /// The card's id. Empty: whichever the driver puts first.
    nvidia_card: String,
}

impl Opts {
    pub fn output(&self) -> &str {
        &self.output
    }

    /// What the viewer depends on: with any of it changed, another one is needed.
    pub fn viewer_key(&self) -> String {
        [&self.output, &self.chunks, &self.map_style, &self.nvidia_card, &self.map_streets.to_string()].map(String::as_str).join("\n")
    }
}

/// Locate the core binary: $COMMA_SYNC_BIN, then next to this app, then PATH.
fn core_bin() -> PathBuf {
    if let Some(p) = std::env::var_os("COMMA_SYNC_BIN") {
        return p.into();
    }
    let name = if cfg!(windows) { "comma-sync.exe" } else { "comma-sync" };
    if let Some(dir) = std::env::current_exe().ok().as_deref().and_then(Path::parent) {
        let beside = dir.join(name);
        if beside.exists() {
            return beside;
        }
    }
    name.into()
}

pub fn core(args: &[&str]) -> Command {
    let mut cmd = quiet(core_bin());
    cmd.args(args).stdin(Stdio::null()).env("PATH", tool_path());
    cmd
}

fn comma_at(cmd: &mut Command, address: &str) {
    if !address.is_empty() {
        cmd.env("COMMA_IP", address);
    }
}

pub fn core_with(opts: &Opts, args: &[&str]) -> Command {
    let flag = |on: bool| if on { "1" } else { "0" };
    let mut cmd = core(args);
    cmd.env("ROOT", &opts.output);
    if !opts.chunks.is_empty() {
        cmd.env("CHUNKS_DIR", &opts.chunks);
    }
    cmd.env("CAMERAS", &opts.cameras)
        .env("WITH_AUDIO", flag(opts.audio))
        .env("CLEAN_RAW", flag(opts.clean))
        .env("WITH_COMBINED", flag(opts.combined))
        .env("PRIMARY_CAM", &opts.primary)
        .env("SECONDARY_CAM", &opts.secondary)
        .env("TERTIARY_CAM", &opts.tertiary)
        .env("WITH_360", flag(opts.vr360))
        .env("VR_VIEW", &opts.vr_view)
        .env("VR_QUALITY", &opts.vr_quality)
        .env("EXTRAS_CODEC", &opts.extras_codec)
        .env("WITH_VERTICAL", flag(opts.vertical))
        .env("VERTICAL_DRIVER_POS", &opts.vertical_pos)
        .env("SYNC_ORDER", if opts.all_first { "all-first" } else { "per-drive" })
        .env("EXTRAS_LAST", flag(opts.extras_last))
        .env("SYNC_ORDER_BY", if opts.newest_first { "newest" } else { "oldest" })
        .env("AT_RISK_FIRST", flag(opts.at_risk_first))
        .env("WITH_TRIPS", flag(opts.trips))
        .env("MAP_STREETS", flag(opts.map_streets))
        .env("MAP_STYLE", &opts.map_style);
    if opts.limit_speed {
        cmd.env("BWLIMIT", "3m");
    }
    comma_at(&mut cmd, &opts.comma_address);
    if !opts.nvidia_card.is_empty() {
        cmd.env("NVENC_GPU", &opts.nvidia_card);
    }
    cmd
}

/// Calls f with each line. Split before decoding, so one odd byte never ends the reading.
fn each_line(from: impl Read, mut f: impl FnMut(String)) {
    for line in BufReader::new(from).split(b'\n').map_while(Result::ok) {
        let s = String::from_utf8_lossy(&line);
        f(s.trim_end_matches('\r').to_string());
    }
}

// ---- syncing and stitching -----------------------------------------------------

/// Start `sync` or `batch …`. The main page gets `core-event` (the core's JSON lines) and
/// `core-stderr` as they come, and `core-done` with the exit code at the end.
#[tauri::command]
pub fn start_job(
    app: AppHandle,
    jobs: State<Jobs>,
    opts: Opts,
    args: Vec<String>,
    when: String,
) -> Result<(), String> {
    {
        let mut busy = jobs.busy.lock().unwrap();
        if *busy {
            return Err("a sync is already running".into());
        }
        *busy = true;
    }
    let free = |e: String| {
        *jobs.busy.lock().unwrap() = false;
        e
    };
    let mut argv: Vec<&str> = args.iter().map(String::as_str).collect();
    argv.push("--json");
    let mut cmd = core_with(&opts, &argv);
    // The core reads settings switched during the run from its standard input (switch_live),
    // and closing that is how it is asked to stop (see stop_child).
    cmd.env("STOP_ON_STDIN_CLOSE", "1").env("LIVE_SETTINGS", "1").stdin(Stdio::piped());
    cmd.stdout(Stdio::piped()).stderr(Stdio::piped());
    let mut child = cmd.spawn().map_err(|e| free(format!("couldn't start the comma-sync core: {e}")))?;
    let (Some(out), Some(err)) = (child.stdout.take(), child.stderr.take()) else {
        return Err(free("couldn't read from the comma-sync core".into()));
    };
    let id = child.id();
    let log = Arc::new(Mutex::new(open_run_log(&logs_dir(&app), &when)));
    write_log(&log, &format!("{} {} - comma-sync {}", crate::app_name(&app), app.package_info().version, args.join(" ")));
    *jobs.job.lock().unwrap() = Some(child);

    let (a, l) = (app.clone(), log.clone());
    let errors = std::thread::spawn(move || {
        each_line(err, |line| {
            write_log(&l, &line);
            let _ = a.emit("core-stderr", line);
        })
    });
    std::thread::spawn(move || {
        each_line(out, |line| {
            if let Some(text) = log_text(&line) {
                write_log(&log, &text);
            }
            let _ = app.emit("core-event", line);
        });
        // Its output ended, so it has exited or is about to. Collect it, unless Stop already
        // took it and is waiting for it.
        let jobs = app.state::<Jobs>();
        let done = {
            let mut slot = jobs.job.lock().unwrap();
            if slot.as_ref().is_some_and(|c| c.id() == id) { slot.take() } else { None }
        };
        let code = done.and_then(|mut c| c.wait().ok()).and_then(|s| s.code());
        let _ = errors.join();
        *jobs.busy.lock().unwrap() = false;
        let _ = app.emit("core-done", code);
    });
    Ok(())
}

/// Pass settings on to the run under way, by the names the core knows them by. It takes them
/// up at the next step it starts.
#[tauri::command]
pub fn switch_live(jobs: State<Jobs>, settings: BTreeMap<String, String>) -> Result<(), String> {
    let mut slot = jobs.job.lock().unwrap();
    let to = slot.as_mut().and_then(|c| c.stdin.as_mut()).ok_or("nothing is running")?;
    writeln!(to, "{}", serde_json::json!(settings)).map_err(|e| e.to_string())
}

#[tauri::command]
pub fn job_running(jobs: State<Jobs>) -> bool {
    jobs.running()
}

/// How long the core gets to stop by itself before it is killed.
const STOP_GRACE: Duration = Duration::from_secs(10);

#[tauri::command]
pub fn cancel_job(app: AppHandle) {
    // On its own thread: a sync command runs on the main thread, which must not wait.
    std::thread::spawn(move || app.state::<Jobs>().stop_and_wait());
}

/// Ask the core to stop by closing its standard input: it then ends its ffmpeg, writes its
/// last messages and removes its temporary files. It is killed only if it doesn't stop in
/// time. Returns whether it stopped by itself.
fn stop_child(mut child: Child, grace: Duration) -> bool {
    drop(child.stdin.take());
    let started = Instant::now();
    while started.elapsed() < grace {
        match child.try_wait() {
            Ok(Some(_)) => return true,
            Ok(None) => std::thread::sleep(Duration::from_millis(50)),
            Err(_) => break,
        }
    }
    let _ = child.kill();
    let _ = child.wait();
    false
}

// ---- logs ----------------------------------------------------------------------

type Log = Arc<Mutex<Option<File>>>;

/// Each run's full log is saved; the newest 50 are kept. `when` is the local time.
fn open_run_log(dir: &Path, when: &str) -> Option<File> {
    let when: String = when.chars().filter(|c| c.is_ascii_digit() || matches!(c, '-' | '_')).collect();
    fs::create_dir_all(dir).ok()?;
    let mut runs: Vec<_> = fs::read_dir(dir)
        .ok()?
        .flatten()
        .map(|e| e.file_name().to_string_lossy().into_owned())
        .filter(|n| n.starts_with("run-") && n.ends_with(".log"))
        .collect();
    runs.sort();
    for old in runs.iter().rev().skip(49) {
        let _ = fs::remove_file(dir.join(old));
    }
    File::create(dir.join(format!("run-{when}.log"))).ok()
}

fn write_log(log: &Log, line: &str) {
    if let Some(f) = log.lock().unwrap().as_mut() {
        let _ = writeln!(f, "{line}");
    }
}

/// What an event says in words, for the log. None for the ones that only move a bar.
fn log_text(line: &str) -> Option<String> {
    let Ok(ev) = serde_json::from_str::<serde_json::Value>(line) else {
        return Some(line.to_string());
    };
    let msg = ev["message"].as_str().filter(|m| !m.is_empty())?;
    match ev["type"].as_str()? {
        "progress" | "side" | "link" | "routedone" | "extra" => None,
        "drive" => Some(format!("==> {msg}")),
        "error" => Some(format!("!! {msg}")),
        _ => Some(msg.to_string()),
    }
}

// ---- scanning ------------------------------------------------------------------

/// A scan may take as long as it needs while it keeps getting somewhere. It is stopped only
/// after this long without a single step: the first for the footage folder (a network drive
/// that stopped answering), the second for the comma, whose list comes in one piece.
const QUIET_FOLDER: Duration = Duration::from_secs(45);
const QUIET_COMMA: Duration = Duration::from_secs(120);

/// List the drives here and on the comma. The core's JSON lines go to `lines` as they come,
/// then one `{"phase":"end", ...}`. A scan already under way is dropped for the new one.
#[tauri::command]
pub fn scan_drives(
    app: AppHandle,
    jobs: State<Jobs>,
    opts: Opts,
    search_new: bool,
    when: String,
    lines: Channel<String>,
) -> Result<(), String> {
    if let Some(mut old) = jobs.scan.lock().unwrap().take() {
        let _ = old.kill();
        let _ = old.wait();
    }
    let mut cmd = core_with(&opts, &["list", "--json", "--stream"]);
    if search_new {
        // Networks the comma has never been found on are otherwise left alone.
        cmd.env("SCAN_NEW_NETWORKS", "1");
    }
    let started = Instant::now();
    let mut child = cmd
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|e| format!("The scan couldn't start: {e}"))?;
    let (Some(out), Some(err)) = (child.stdout.take(), child.stderr.take()) else {
        return Err("The scan couldn't start.".into());
    };
    let id = child.id();
    *jobs.scan.lock().unwrap() = Some(child);

    let errors = std::thread::spawn(move || {
        let mut text = String::new();
        each_line(err, |l| {
            text.push_str(&l);
            text.push('\n');
        });
        text
    });

    // (last step, still reading the footage folder, stopped for want of a step)
    let beat = Arc::new(Mutex::new((Instant::now(), true, false)));
    let (a, b) = (app.clone(), beat.clone());
    std::thread::spawn(move || loop {
        std::thread::sleep(Duration::from_secs(1));
        let jobs = a.state::<Jobs>();
        let mut slot = jobs.scan.lock().unwrap();
        let Some(c) = slot.as_mut().filter(|c| c.id() == id) else { return };
        let mut b = b.lock().unwrap();
        if !b.2 && b.0.elapsed() > if b.1 { QUIET_FOLDER } else { QUIET_COMMA } {
            b.2 = true;
            let _ = c.kill();
        }
    });

    std::thread::spawn(move || {
        let (mut bytes, mut local_at, mut problem) = (0usize, None, String::new());
        each_line(out, |line| {
            bytes += line.len() + 1;
            let v: serde_json::Value = serde_json::from_str(&line).unwrap_or_default();
            {
                let mut b = beat.lock().unwrap();
                if v["phase"] == "local" {
                    b.1 = false;
                    local_at = Some(started.elapsed());
                }
                // The comma's steps don't show that the footage folder is still answering.
                if !b.1 || v["stage"] != "comma" {
                    b.0 = Instant::now();
                }
            }
            if v["phase"] == "problem" {
                problem = v["message"].as_str().unwrap_or("").to_string();
            }
            let _ = lines.send(line);
        });
        let mine = {
            let jobs = app.state::<Jobs>();
            let mut slot = jobs.scan.lock().unwrap();
            if slot.as_ref().is_some_and(|c| c.id() == id) { slot.take() } else { None }
        };
        let Some(mut c) = mine else { return }; // a newer scan took over
        let code = c.wait().ok().and_then(|s| s.code());
        let stderr = errors.join().unwrap_or_default();
        let gave_up = beat.lock().unwrap().2;
        let took = started.elapsed().as_secs_f64();
        let local = local_at.map(|d| d.as_secs_f64());
        append_index_log(
            &logs_dir(&app).join("index.log"),
            &format!(
                "[{when}] exit={code:?} stdout={bytes}B took={took:.2}s (this computer at {:.2}s){}\nROOT={}\nCHUNKS={}\nproblem: {problem}\nstderr: {}\n\n",
                local.unwrap_or(-1.0),
                if gave_up { " - stopped: no progress" } else { "" },
                opts.output,
                opts.chunks,
                stderr.trim(),
            ),
        );
        let _ = lines.send(
            serde_json::json!({
                "phase": "end", "ok": code == Some(0), "gaveUp": gave_up, "localSecs": local,
                "why": unreachable_reason(&stderr),
            })
            .to_string(),
        );
    });
    Ok(())
}

/// The core reports why it couldn't list the comma as one "comma unreachable:" line.
fn unreachable_reason(stderr: &str) -> String {
    stderr
        .lines()
        .rev()
        .find_map(|l| l.strip_prefix("comma unreachable: "))
        .unwrap_or("")
        .to_string()
}

/// Kept to its last half megabyte.
fn append_index_log(path: &Path, text: &str) {
    if let Some(dir) = path.parent() {
        let _ = fs::create_dir_all(dir);
    }
    if fs::metadata(path).is_ok_and(|m| m.len() > 1_000_000) {
        if let Ok(d) = fs::read(path) {
            let _ = fs::write(path, &d[d.len() - 500_000..]);
        }
    }
    if let Ok(mut f) = OpenOptions::new().create(true).append(true).open(path) {
        let _ = f.write_all(text.as_bytes());
    }
}

// ---- small questions -----------------------------------------------------------

/// Off the main thread, which would freeze the window for as long as the answer takes.
pub async fn off_main<T: Send + 'static>(f: impl FnOnce() -> T + Send + 'static) -> Result<T, String> {
    tauri::async_runtime::spawn_blocking(f).await.map_err(|e| e.to_string())
}

/// Fetch stills of drives that are only on the comma, as (drive, name), into the folder the
/// other thumbnails are kept in. `lines` gets the name of each as it comes in.
#[tauri::command]
pub async fn comma_pictures(app: AppHandle, opts: Opts, want: Vec<(String, String)>, lines: Channel<String>) -> Result<(), String> {
    off_main(move || {
        let dir = thumbs_dir(&app).ok_or("there is no cache folder")?;
        let missing = want.iter().filter(|(_, stamp)| is_stamp(stamp) && !dir.join(format!("{stamp}.jpg")).exists());
        let args: Vec<String> = missing.map(|(route, stamp)| format!("{route}={stamp}")).collect();
        if args.is_empty() {
            return Ok(());
        }
        ask_core(core_with(&opts, &["pictures"]).arg(&dir).args(args), |l| {
            let v: serde_json::Value = serde_json::from_str(&l).unwrap_or_default();
            if let (Some("picture"), Some(name)) = (v["type"].as_str(), v["message"].as_str()) {
                let _ = lines.send(name.into());
            }
        })
    })
    .await?
}

/// Whether the comma is on the network: its last address and its name, never a sweep.
#[tauri::command]
pub async fn comma_here(output: String, address: String) -> Result<bool, String> {
    off_main(move || {
        let mut cmd = core(&["discover", "--json"]);
        cmd.env("AUTO_DISCOVER", "0").env("QUIET_CHECK", "1").env("ROOT", output);
        comma_at(&mut cmd, &address);
        cmd.output().is_ok_and(|o| o.status.success())
    })
    .await
}

/// This computer's SSH key, as {state, public, why}. With `create`, one is made first; the core never
/// writes over what is there.
#[tauri::command]
pub async fn ssh_key(create: bool) -> Result<serde_json::Value, String> {
    off_main(move || {
        let out = core(if create { &["ssh-key", "--json", "--create"] } else { &["ssh-key", "--json"] }).output().map_err(|e| e.to_string())?;
        if !out.status.success() {
            return Err(what_went_wrong(&String::from_utf8_lossy(&out.stderr)));
        }
        serde_json::from_slice(&out.stdout).map_err(|e| e.to_string())
    })
    .await?
}

/// The NVIDIA cards in this computer, as [{id, name}].
#[tauri::command]
pub async fn nvidia_cards() -> Result<serde_json::Value, String> {
    off_main(|| {
        let out = core(&["gpu", "--json"]).output().map_err(|e| e.to_string())?;
        serde_json::from_slice(&out.stdout).map_err(|e| e.to_string())
    })
    .await?
}

/// Which format this computer makes the extra videos in faster: "h264" or "h265". The core
/// measures it the first time, which takes a few seconds, and answers on its last line.
#[tauri::command]
pub async fn video_format(card: String) -> Result<String, String> {
    off_main(move || {
        let mut cmd = core(&["video-format", "--json"]);
        if !card.is_empty() {
            cmd.env("NVENC_GPU", &card);
        }
        let out = cmd.output().map_err(|e| e.to_string())?;
        let text = String::from_utf8_lossy(&out.stdout);
        let last: serde_json::Value = serde_json::from_str(text.lines().last().unwrap_or("")).map_err(|e| e.to_string())?;
        Ok(last["best"].as_str().unwrap_or("").to_string())
    })
    .await?
}

/// Ask the core whether a newer release exists (it reads GitHub's public release list and
/// sends nothing). Returns {updateAvailable, latest, tag, url}.
#[tauri::command]
pub async fn check_update(app: AppHandle) -> Result<serde_json::Value, String> {
    let version = app.package_info().version.to_string();
    off_main(move || {
        let out = core(&["update-check", "--current", &version, "--json"]).output().map_err(|e| e.to_string())?;
        serde_json::from_slice(&out.stdout).map_err(|e| e.to_string())
    })
    .await?
}

/// Run one of the core's short commands. Its lines go to `each`; what went wrong comes back
/// in the core's own words.
fn ask_core(cmd: &mut Command, each: impl FnMut(String)) -> Result<(), String> {
    let child = cmd.stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().map_err(|e| e.to_string())?;
    hear_out(child, each)
}

fn hear_out(mut child: Child, mut each: impl FnMut(String)) -> Result<(), String> {
    let (out, err) = (child.stdout.take(), child.stderr.take());
    let errors = std::thread::spawn(move || {
        let mut text = String::new();
        if let Some(e) = err {
            each_line(e, |l| {
                text.push_str(&l);
                text.push('\n');
            });
        }
        text
    });
    if let Some(o) = out {
        each_line(o, &mut each);
    }
    let ok = child.wait().map_err(|e| e.to_string())?.success();
    let said = errors.join().unwrap_or_default();
    if ok { Ok(()) } else { Err(what_went_wrong(&said)) }
}

fn what_went_wrong(stderr: &str) -> String {
    stderr.lines().rev().find_map(|l| l.strip_prefix("!! ")).unwrap_or("it stopped unexpectedly").to_string()
}

/// Open the map of where a drive went, drawn first for a drive that has none yet. With a
/// light and a dark one, the one that goes with how the app looks now. Returns why the streets
/// that should be on it aren't.
#[tauri::command]
pub async fn open_trip_map(output: String, stamp: String, streets: bool, style: String, dark: bool) -> Result<Option<String>, String> {
    off_main(move || {
        let mut said = String::new();
        ask_core(
            core(&["tripmap", &stamp])
                .env("ROOT", &output)
                .env("MAP_STREETS", if streets { "1" } else { "0" })
                .env("MAP_STYLE", &style),
            |l| said = l,
        )?;
        let v: serde_json::Value = serde_json::from_str(&said).map_err(|e| e.to_string())?;
        let file = v["dark"].as_str().filter(|_| dark).or(v["file"].as_str());
        browse_path(Path::new(file.ok_or("it has no map")?));
        Ok(v["noStreets"].as_str().map(String::from))
    })
    .await?
}

// ---- maps to use without the internet ------------------------------------------------

/// The states and countries there are maps of, and which of them are here.
#[tauri::command]
pub async fn map_regions() -> Result<serde_json::Value, String> {
    off_main(|| {
        let mut said = String::new();
        ask_core(&mut core(&["map-regions"]), |l| said = l)?;
        serde_json::from_str(&said).map_err(|e| e.to_string())
    })
    .await?
}

/// Ask whether there are newer maps than the ones here; `map_regions` says which from then on.
#[tauri::command]
pub async fn map_updates() -> Result<(), String> {
    off_main(|| ask_core(&mut core(&["map-updates"]), |_| {})).await?
}

/// Download the maps of a region. The core's progress goes to `lines`. Returns true once they are
/// here, false when it was stopped.
#[tauri::command]
pub async fn get_maps(app: AppHandle, id: String, lines: Channel<String>) -> Result<bool, String> {
    off_main(move || {
        let jobs = app.state::<Jobs>();
        let mut child = core(&["get-maps", &id, "--json"])
            .env("STOP_ON_STDIN_CLOSE", "1")
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|e| e.to_string())?;
        *jobs.maps.lock().unwrap() = child.stdin.take();
        let result = hear_out(child, |l| {
            let _ = lines.send(l);
        });
        let stopped = jobs.maps.lock().unwrap().take().is_none();
        if stopped { Ok(false) } else { result.map(|()| true) }
    })
    .await?
}

#[tauri::command]
pub fn stop_maps(jobs: State<Jobs>) {
    jobs.maps.lock().unwrap().take();
}

#[tauri::command]
pub async fn drop_maps(id: String) -> Result<(), String> {
    off_main(move || ask_core(&mut core(&["drop-maps", &id]), |_| {})).await?
}

// ---- one-click updates (only when switched on in the settings) ----------------------

/// Whether this copy can replace itself: {"kind": "deb"}, or {"why": "…"}.
#[tauri::command]
pub async fn update_support() -> Result<serde_json::Value, String> {
    off_main(|| {
        let program = std::env::current_exe().map_err(|e| e.to_string())?;
        let out = core(&["update-support", "--app"]).arg(program).output().map_err(|e| e.to_string())?;
        serde_json::from_slice(&out.stdout).map_err(|e| e.to_string())
    })
    .await?
}

/// Download, check and prepare the newest version. The core's progress goes to `lines`. Once
/// this returns Ok, a helper waits for the app to close, and then opens the new version.
#[tauri::command]
pub async fn install_update(app: AppHandle, lines: Channel<String>) -> Result<(), String> {
    if app.state::<Jobs>().running() {
        return Err("a sync is running".into());
    }
    let version = app.package_info().version.to_string();
    off_main(move || {
        // Asked before the new version is put in: afterwards Linux calls this one deleted.
        let program = std::env::current_exe().map_err(|e| e.to_string())?;
        ask_core(core(&["update-install", "--current", &version, "--json", "--app"]).arg(&program), |l| {
            let _ = lines.send(l);
        })?;
        let me = std::process::id().to_string();
        ask_core(core(&["update-apply", "--pid", &me, "--app"]).arg(&program), |_| {})
    })
    .await?
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn says_what_went_wrong() {
        assert_eq!(what_went_wrong("==> Downloading\n!! first\n!! the disk is full\n"), "the disk is full");
        assert_eq!(what_went_wrong(""), "it stopped unexpectedly");
    }

    #[cfg(unix)]
    #[test]
    fn asks_the_core() {
        let mut got = vec![];
        let sh = |s: &str| { let mut c = Command::new("sh"); c.args(["-c", s]); c };
        assert_eq!(ask_core(&mut sh("echo one; echo two"), |l| got.push(l)), Ok(()));
        assert_eq!(got, ["one", "two"]);
        assert_eq!(ask_core(&mut sh("echo '!! no map' >&2; exit 1"), |_| {}), Err("no map".into()));
    }

    #[test]
    fn finds_the_reason() {
        let s = "==> Scanning\ncomma unreachable: no comma found on 10.1.2.0/24\nbye\n";
        assert_eq!(unreachable_reason(s), "no comma found on 10.1.2.0/24");
        assert_eq!(unreachable_reason("all fine\n"), "");
    }

    #[test]
    fn logs_words_not_progress() {
        assert_eq!(log_text(r#"{"type":"progress","percent":4,"message":"verifying"}"#), None);
        assert_eq!(log_text(r#"{"type":"side","phase":"out","percent":4,"message":"Copying it over"}"#), None);
        assert_eq!(log_text(r#"{"type":"drive","message":"Drive 1/2"}"#).as_deref(), Some("==> Drive 1/2"));
        assert_eq!(log_text(r#"{"type":"error","message":"no"}"#).as_deref(), Some("!! no"));
        assert_eq!(log_text("not json").as_deref(), Some("not json"));
    }

    #[test]
    fn an_odd_byte_doesnt_end_the_reading() {
        let mut got = vec![];
        each_line(&b"one\r\n\xff two\nthree"[..], |l| got.push(l));
        assert_eq!(got, ["one", "\u{fffd} two", "three"]);
    }

    #[test]
    fn keeps_fifty_run_logs() {
        let dir = std::env::temp_dir().join(format!("comma-sync-test-logs-{}", std::process::id()));
        for i in 0..60 {
            fs::create_dir_all(&dir).unwrap();
            File::create(dir.join(format!("run-2026-01-01_10-00-{i:02}.log"))).unwrap();
        }
        File::create(dir.join("index.log")).unwrap();
        assert!(open_run_log(&dir, "2026-01-02_10-00-00/../x").is_some());
        let names: Vec<_> = fs::read_dir(&dir).unwrap().flatten().map(|e| e.file_name().into_string().unwrap()).collect();
        assert_eq!(names.len(), 51); // fifty runs and the index log
        assert!(names.contains(&"run-2026-01-02_10-00-00.log".to_string()));
        assert!(!names.contains(&"run-2026-01-01_10-00-10.log".to_string()));
        fs::remove_dir_all(&dir).unwrap();
    }

    #[cfg(unix)]
    #[test]
    fn stop_asks_first_and_kills_only_if_ignored() {
        let run = |script: &str| Command::new("sh").args(["-c", script]).stdin(Stdio::piped()).spawn().unwrap();
        assert!(stop_child(run("cat >/dev/null"), Duration::from_secs(5)));
        assert!(!stop_child(run("exec sleep 30"), Duration::from_millis(300)));
    }
}
