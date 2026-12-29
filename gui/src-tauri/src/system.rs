// What the app needs from the computer it runs on.
use std::ffi::OsStr;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::{Condvar, Mutex};

use tauri::{AppHandle, Manager, Url};

/// A command that never opens a console window. On Windows every console program started by
/// a windowed app gets one otherwise, and so does each ffmpeg the core starts.
pub fn quiet(program: impl AsRef<OsStr>) -> Command {
    #[allow(unused_mut)]
    let mut cmd = Command::new(program);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        cmd.creation_flags(CREATE_NO_WINDOW);
    }
    cmd
}

/// Waits for a fire-and-forget child on its own thread, so it doesn't linger as a zombie.
fn reap(child: std::io::Result<std::process::Child>) {
    if let Ok(mut c) = child {
        std::thread::spawn(move || {
            let _ = c.wait();
        });
    }
}

pub fn logs_dir(app: &AppHandle) -> PathBuf {
    app.path().app_log_dir().unwrap_or_else(|_| std::env::temp_dir().join("comma-sync-logs"))
}

// ---- opening things ------------------------------------------------------------

/// The address to open if it is one of this project's own GitHub pages, else None. The
/// parsed form is returned, so what was checked (with any ".." resolved) is what opens.
fn trusted_release_url(url: &str) -> Option<String> {
    let u = Url::parse(url).ok()?;
    let ours = u.scheme() == "https"
        && u.host_str() == Some("github.com")
        && u.port().is_none()
        && u.username().is_empty()
        && u.password().is_none()
        && u.path().starts_with("/sourylime/comma-sync/");
    ours.then(|| u.to_string())
}

fn browse(url: &str) {
    // Not `cmd /C start`: that is a shell, which gives characters like & a meaning.
    #[cfg(target_os = "windows")]
    let child = quiet("rundll32").args(["url.dll,FileProtocolHandler", url]).spawn();
    #[cfg(target_os = "macos")]
    let child = quiet("open").arg(url).spawn();
    #[cfg(all(unix, not(target_os = "macos")))]
    let child = quiet("xdg-open").arg(url).spawn();
    reap(child);
}

/// Open a file with the program the user has for it, or a folder in the file manager.
pub fn browse_path(path: &Path) {
    #[cfg(target_os = "windows")]
    reap(Command::new("explorer").arg(path).spawn());
    #[cfg(not(target_os = "windows"))]
    browse(&path.to_string_lossy());
}

/// Open the update banner's page in the default browser. Nothing but this project's GitHub
/// is ever opened, whatever address the update check came back with.
#[tauri::command]
pub fn open_url(url: String) -> Result<(), String> {
    browse(&trusted_release_url(&url).ok_or("that link isn't Comma Sync's GitHub page, so it wasn't opened")?);
    Ok(())
}

/// A drive's name is also its folder's: anything that could lead elsewhere is refused.
pub fn is_stamp(s: &str) -> bool {
    !s.is_empty() && !s.starts_with('.') && s.chars().all(|c| c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.'))
}

/// Show a drive's videos in the file manager, or the raw footage while it has none.
#[tauri::command]
pub fn reveal_drive(output: String, chunks: String, stamp: String) {
    let videos = Path::new(&output).join(&stamp);
    let raw = PathBuf::from(chunks);
    if is_stamp(&stamp) && videos.is_dir() {
        browse_path(&videos);
    } else if raw.is_dir() {
        browse_path(&raw);
    }
}

/// Open the folder the videos are in.
#[tauri::command]
pub fn open_footage(output: String) {
    let dir = Path::new(&output);
    if dir.is_dir() {
        browse_path(dir);
    }
}

#[tauri::command]
pub fn show_logs(app: AppHandle) {
    let dir = logs_dir(&app);
    let _ = std::fs::create_dir_all(&dir);
    browse_path(&dir);
}

// ---- tools ---------------------------------------------------------------------

fn find_tool(name: &str) -> Option<PathBuf> {
    let file = if cfg!(windows) { format!("{name}.exe") } else { name.to_string() };
    std::env::split_paths(&std::env::var_os("PATH")?).map(|d| d.join(&file)).find(|p| p.is_file())
}

/// Where ffmpeg and ffprobe are; null for one that isn't installed.
#[tauri::command]
pub fn tools() -> serde_json::Value {
    serde_json::json!({ "ffmpeg": find_tool("ffmpeg"), "ffprobe": find_tool("ffprobe") })
}

/// Put the ffmpeg that comes with the app (Windows, AppImage, .rpm) where everything this
/// app starts looks for it. One the computer already has comes first, since it may use more
/// of its hardware, unless it can't make these videos (some distributions ship it without
/// the x264 encoder).
pub fn use_bundled_ffmpeg(dir: &Path) {
    let program = if cfg!(windows) { "ffmpeg.exe" } else { "ffmpeg" };
    if !dir.join(program).is_file() {
        return;
    }
    let theirs = find_tool("ffmpeg").is_some() && find_tool("ffprobe").is_some() && has_x264();
    let path = std::env::var_os("PATH").unwrap_or_default();
    if let Some(path) = search_path(&path, dir, theirs) {
        std::env::set_var("PATH", path);
    }
}

fn has_x264() -> bool {
    quiet("ffmpeg")
        .args(["-hide_banner", "-encoders"])
        .output()
        .is_ok_and(|o| String::from_utf8_lossy(&o.stdout).contains("libx264"))
}

/// The search path with `dir` added: after what is there, or before it.
fn search_path(path: &OsStr, dir: &Path, after: bool) -> Option<std::ffi::OsString> {
    let mut dirs: Vec<PathBuf> = std::env::split_paths(path).collect();
    dirs.insert(if after { dirs.len() } else { 0 }, dir.to_path_buf());
    std::env::join_paths(dirs).ok()
}

// ---- thumbnails ----------------------------------------------------------------

/// Lets two through at a time: each reads a video, maybe from a network drive.
struct Turns(Mutex<u32>, Condvar);
static THUMBS: Turns = Turns(Mutex::new(2), Condvar::new());

impl Turns {
    fn take<T>(&self, f: impl FnOnce() -> T) -> T {
        let mut n = self.1.wait_while(self.0.lock().unwrap(), |n| *n == 0).unwrap();
        *n -= 1;
        drop(n);
        let r = f();
        *self.0.lock().unwrap() += 1;
        self.1.notify_one();
        r
    }
}

pub fn thumbs_dir(app: &AppHandle) -> Option<PathBuf> {
    app.path().app_cache_dir().ok().map(|d| d.join("thumbs"))
}

/// A still from a drive's video (JPEG bytes), made once with ffmpeg and kept in this app's
/// cache folder, never the footage drive. Empty if there is none to be had.
#[tauri::command]
pub async fn thumbnail(app: AppHandle, output: String, stamp: String) -> tauri::ipc::Response {
    let dir = thumbs_dir(&app);
    let bytes = tauri::async_runtime::spawn_blocking(move || {
        let dir = dir?;
        if !is_stamp(&stamp) {
            return None;
        }
        let file = dir.join(format!("{stamp}.jpg"));
        if let Ok(b) = std::fs::read(&file) {
            return Some(b);
        }
        std::fs::create_dir_all(&dir).ok()?;
        THUMBS.take(|| make_thumbnail(&Path::new(&output).join(&stamp), &stamp, &file))
    })
    .await
    .ok()
    .flatten();
    tauri::ipc::Response::new(bytes.unwrap_or_default())
}

fn make_thumbnail(folder: &Path, stamp: &str, to: &Path) -> Option<Vec<u8>> {
    let part = to.with_extension("part.jpg");
    for cam in ["wide", "road", "driver"] {
        let video = folder.join(format!("{stamp}__{cam}.mp4"));
        if !video.is_file() {
            continue;
        }
        for at in ["20", "1"] {
            let made = quiet("ffmpeg")
                .args(["-y", "-v", "error", "-nostdin", "-ss", at, "-i"])
                .arg(&video)
                .args(["-frames:v", "1", "-vf", "scale=192:-2", "-q:v", "4"])
                .arg(&part)
                .output();
            if made.is_ok_and(|o| o.status.success()) {
                if let Ok(b) = std::fs::read(&part) {
                    let _ = std::fs::rename(&part, to);
                    return Some(b);
                }
            }
        }
    }
    None
}

// ---- folders -------------------------------------------------------------------

/// Free and total bytes on the drives holding these folders; null where it can't be told.
#[tauri::command]
pub async fn folder_space(paths: Vec<String>) -> serde_json::Value {
    tauri::async_runtime::spawn_blocking(move || {
        let mut args = vec!["space", "--json"];
        args.extend(paths.iter().map(String::as_str));
        let out = crate::jobs::core(&args).output().ok()?;
        serde_json::from_slice(&out.stdout).ok()
    })
    .await
    .ok()
    .flatten()
    .unwrap_or_default()
}

/// Why a chosen folder can't be reached right now, or null: the drive or share it is on
/// isn't connected. A folder that just doesn't exist yet on a connected drive is fine: the
/// first sync creates it. Async, because a share that went away can take a while to say so.
#[tauri::command]
pub async fn folder_status(path: String) -> Option<String> {
    tauri::async_runtime::spawn_blocking(move || missing_drive(&path)).await.ok().flatten()
}

#[cfg(windows)]
fn missing_drive(path: &str) -> Option<String> {
    use std::path::{Component, Prefix};
    let Some(Component::Prefix(p)) = Path::new(path).components().next() else { return None };
    let mut root = p.as_os_str().to_os_string();
    root.push("\\");
    if Path::new(&root).is_dir() {
        return None;
    }
    let name = p.as_os_str().to_string_lossy().into_owned();
    Some(match p.kind() {
        Prefix::UNC(..) | Prefix::VerbatimUNC(..) => format!(
            "The network share “{name}” isn't connected. Open it in File Explorer before starting a transfer."
        ),
        _ => format!("Drive “{name}” isn't connected. Plug it in before starting a transfer."),
    })
}

#[cfg(unix)]
fn missing_drive(path: &str) -> Option<String> {
    use std::os::unix::fs::MetadataExt;
    if path.is_empty() || Path::new(path).is_dir() {
        return None;
    }
    let parts: Vec<&str> = path.split('/').filter(|s| !s.is_empty()).collect();
    // A network share opened in the file manager (GVFS: smb, nfs, afp...) lives at
    // /run/user/<uid>/gvfs/<mount>. When the share isn't connected that folder is simply
    // absent, and nothing can be written in its place.
    if let ["run", "user", uid, "gvfs", share, ..] = parts.as_slice() {
        if Path::new(&format!("/run/user/{uid}/gvfs/{share}")).is_dir() {
            return None;
        }
        let name = share.split(',').find_map(|kv| kv.strip_prefix("share=")).unwrap_or(share).replace("%20", " ");
        return Some(format!(
            "The network share “{name}” isn't connected. Open it in the file manager (or choose the folder again) before starting a transfer."
        ));
    }
    let depth = match parts.as_slice() {
        ["media", _, _, ..] => 3,
        ["run", "media", _, _, ..] => 4,
        ["mnt", _, ..] => 2,
        _ => return None,
    };
    let root = format!("/{}", parts[..depth].join("/"));
    let parent = format!("/{}", parts[..depth - 1].join("/"));
    // Mounted means the drive's folder is on a different device from its parent.
    let mounted = match (std::fs::metadata(root), std::fs::metadata(parent)) {
        (Ok(r), Ok(p)) => r.dev() != p.dev(),
        _ => false,
    };
    (!mounted)
        .then(|| format!("“{}” isn't connected. Plug the drive in before starting a transfer.", parts[depth - 1]))
}

// ---- battery and notifications -------------------------------------------------

/// The internal battery: {"onBattery": bool, "percent": n}, or null without one.
#[tauri::command]
pub fn battery() -> Option<serde_json::Value> {
    let (on_battery, percent) = battery_state()?;
    Some(serde_json::json!({ "onBattery": on_battery, "percent": percent }))
}

#[cfg(target_os = "linux")]
fn battery_state() -> Option<(bool, u8)> {
    for e in std::fs::read_dir("/sys/class/power_supply").ok()?.flatten() {
        let read = |f: &str| std::fs::read_to_string(e.path().join(f)).unwrap_or_default().trim().to_string();
        // A wireless mouse has a battery too; those say so in "scope".
        if read("type") == "Battery" && read("scope") != "Device" {
            return Some((read("status") == "Discharging", read("capacity").parse().ok()?));
        }
    }
    None
}

#[cfg(windows)]
fn battery_state() -> Option<(bool, u8)> {
    #[repr(C)]
    #[derive(Default)]
    struct PowerStatus {
        ac_line: u8,
        battery_flag: u8,
        battery_percent: u8,
        reserved: u8,
        battery_secs: u32,
        battery_full_secs: u32,
    }
    #[link(name = "kernel32")]
    extern "system" {
        fn GetSystemPowerStatus(status: *mut PowerStatus) -> i32;
    }
    let mut s = PowerStatus::default();
    // SAFETY: the struct is laid out as SYSTEM_POWER_STATUS, and the call only fills it in.
    let ok = unsafe { GetSystemPowerStatus(&mut s) } != 0;
    // 128 = no battery, 255 = not known.
    (ok && s.battery_flag & 128 == 0 && s.battery_percent <= 100).then_some((s.ac_line == 0, s.battery_percent))
}

#[cfg(not(any(target_os = "linux", windows)))]
fn battery_state() -> Option<(bool, u8)> {
    None
}

/// A desktop notification with a sound, so the end of a long run (or a dying battery) is
/// noticed with the screen off.
#[tauri::command]
pub fn notify(app: AppHandle, title: String, body: String, urgent: bool) {
    #[cfg(target_os = "linux")]
    {
        let mut n = quiet("notify-send");
        n.args(["-a", &crate::app_name(&app)]);
        if urgent {
            n.args(["-u", "critical"]);
        }
        reap(n.arg("--").arg(&title).arg(&body).spawn());
        let sound = if urgent {
            "/usr/share/sounds/freedesktop/stereo/alarm-clock-elapsed.oga"
        } else {
            "/usr/share/sounds/freedesktop/stereo/complete.oga"
        };
        if Path::new(sound).exists() {
            reap(quiet("paplay").arg(sound).spawn());
        }
    }
    #[cfg(windows)]
    {
        use tauri_plugin_notification::NotificationExt;
        let _ = app.notification().builder().title(&title).body(&body).show();
    }
    let _ = (&app, &title, &body, urgent);
}

// ---- open at login -------------------------------------------------------------

#[tauri::command]
pub fn login_item(app: AppHandle) -> bool {
    login::is_on(&crate::app_name(&app))
}

#[tauri::command]
pub fn set_login_item(app: AppHandle, on: bool) -> Result<(), String> {
    login::set(&crate::app_name(&app), on).map_err(|e| e.to_string())
}

/// What to start at login: an AppImage's own file (the program inside it is unpacked
/// somewhere new each time), a launcher that says it wraps this app, or this program.
#[cfg(unix)]
fn launch_path() -> std::io::Result<PathBuf> {
    for var in ["COMMA_SYNC_LAUNCHER", "APPIMAGE"] {
        if let Some(p) = std::env::var_os(var).map(PathBuf::from).filter(|p| p.is_file()) {
            return Ok(p);
        }
    }
    std::env::current_exe()
}

#[cfg(unix)]
mod login {
    use std::io;
    use std::path::{Path, PathBuf};

    fn file(name: &str) -> io::Result<PathBuf> {
        let config = std::env::var_os("XDG_CONFIG_HOME")
            .map(PathBuf::from)
            .filter(|p| p.is_absolute())
            .or_else(|| Some(PathBuf::from(std::env::var_os("HOME")?).join(".config")))
            .ok_or(io::ErrorKind::NotFound)?;
        Ok(config.join("autostart").join(format!("{}.desktop", name.to_lowercase().replace(' ', "-"))))
    }

    /// An autostart entry. In Exec, a quoted argument needs " ` $ and \ escaped, and % is
    /// written twice.
    pub fn entry(name: &str, program: &Path) -> String {
        let mut exec = String::new();
        for c in program.to_string_lossy().chars() {
            match c {
                '"' | '`' | '$' => exec.extend(['\\', '\\', c]),
                '\\' => exec.push_str("\\\\\\\\"),
                '%' => exec.push_str("%%"),
                _ => exec.push(c),
            }
        }
        format!("[Desktop Entry]\nType=Application\nName={name}\nExec=\"{exec}\"\nX-GNOME-Autostart-enabled=true\n")
    }

    pub fn is_on(name: &str) -> bool {
        file(name).is_ok_and(|f| f.is_file())
    }

    pub fn set(name: &str, on: bool) -> io::Result<()> {
        let f = file(name)?;
        if on {
            if let Some(dir) = f.parent() {
                std::fs::create_dir_all(dir)?;
            }
            std::fs::write(&f, entry(name, &super::launch_path()?))
        } else {
            match std::fs::remove_file(&f) {
                Err(e) if e.kind() != io::ErrorKind::NotFound => Err(e),
                _ => Ok(()),
            }
        }
    }
}

/// The per-user list of programs Windows starts at login.
#[cfg(windows)]
mod login {
    use std::io;

    const RUN: &str = r"HKCU\Software\Microsoft\Windows\CurrentVersion\Run";

    fn reg(args: &[&str]) -> io::Result<bool> {
        Ok(super::quiet("reg").args(args).output()?.status.success())
    }

    pub fn is_on(name: &str) -> bool {
        reg(&["query", RUN, "/v", name]).unwrap_or(false)
    }

    pub fn set(name: &str, on: bool) -> io::Result<()> {
        let ok = if on {
            let program = format!("\"{}\"", std::env::current_exe()?.display());
            reg(&["add", RUN, "/v", name, "/t", "REG_SZ", "/d", &program, "/f"])?
        } else {
            !is_on(name) || reg(&["delete", RUN, "/v", name, "/f"])?
        };
        if ok { Ok(()) } else { Err(io::Error::other("Windows didn't accept the change")) }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_this_projects_github_opens() {
        let ok = "https://github.com/sourylime/comma-sync/releases/tag/v9.9.9";
        assert_eq!(trusted_release_url(ok).as_deref(), Some(ok));
        for bad in [
            "",
            "calc.exe",
            "file:///etc/passwd",
            "http://github.com/sourylime/comma-sync/releases",
            "https://github.com.example.com/sourylime/comma-sync/releases",
            "https://github.com@example.com/sourylime/comma-sync/releases",
            &format!("https://{}@github.com/sourylime/comma-sync/releases", "user"),
            "https://github.com:8443/sourylime/comma-sync/releases",
            "https://github.com/someone-else/comma-sync/releases",
            "https://github.com/sourylime/comma-sync-fake/releases",
            "https://github.com/sourylime/comma-sync/../../someone-else/x",
            "https://github.com/sourylime/comma-sync/%2e%2e/%2e%2e/someone-else/x",
        ] {
            assert_eq!(trusted_release_url(bad), None, "{bad}");
        }
    }

    #[test]
    fn the_bundled_ffmpeg_goes_before_or_after() {
        let there = std::env::join_paths(["a", "b"]).unwrap();
        for (after, want) in [(true, ["a", "b", "x"]), (false, ["x", "a", "b"])] {
            let got = search_path(&there, Path::new("x"), after).unwrap();
            assert_eq!(got, std::env::join_paths(want).unwrap());
        }
    }

    #[test]
    fn names_that_lead_elsewhere() {
        assert!(is_stamp("2026-01-02_10-00-00"));
        for bad in ["", "..", "../x", "a/b", "a\\b", ".hidden"] {
            assert!(!is_stamp(bad), "{bad}");
        }
    }

    #[cfg(unix)]
    #[test]
    fn autostart_entry_quotes_the_program() {
        let e = login::entry("Comma Sync", Path::new("/opt/my apps/100%/comma-sync-gui"));
        assert!(e.contains("\nExec=\"/opt/my apps/100%%/comma-sync-gui\"\n"), "{e}");
    }

    #[cfg(unix)]
    #[test]
    fn says_which_drive_is_missing() {
        assert_eq!(missing_drive("/"), None);
        assert_eq!(missing_drive("/home/user/not-made-yet"), None);
        assert!(missing_drive("/media/user/Trip Disk/Comma").unwrap().contains("“Trip Disk”"));
        assert!(missing_drive("/run/user/1/gvfs/smb-share:server=x,share=my%20share/a").unwrap().contains("“my share”"));
    }
}
