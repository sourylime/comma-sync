// The Viewer page: a drive's videos beside its map. The page and all that is on it come from the core
// (`comma-sync viewer`), which answers this computer only, at an address nobody else knows. It runs
// from the first drive that is opened until the window is closed or the folders are others.
use std::io::{BufRead, BufReader};
use std::path::{Path, PathBuf};
use std::process::{ChildStdin, Stdio};
use std::sync::Mutex;

use tauri::{AppHandle, Emitter, Manager, State, WebviewWindow};
use tauri_plugin_dialog::DialogExt;

use crate::jobs::{core_with, off_main, Opts};
use crate::system::{browse_path, is_stamp, show_file};

#[derive(Default)]
pub struct Viewer(Mutex<Option<Served>>);

struct Served {
    /// The core ends when this closes, also if the app goes away.
    _hold: ChildStdin,
    id: u32,
    from: String,
    output: PathBuf,
    address: String,
    /// Where the core keeps what it makes for the page, such as clips.
    kept: PathBuf,
}

impl Viewer {
    pub fn close(&self) {
        self.0.lock().unwrap().take();
    }
}

/// The address of the viewer's page, for the drives in this output folder.
#[tauri::command]
pub async fn open_viewer(app: AppHandle, opts: Opts) -> Result<String, String> {
    off_main(move || {
        let state = app.state::<Viewer>();
        let mut slot = state.0.lock().unwrap(); // held until it answers: a second question waits for the same one
        let from = opts.viewer_key();
        if let Some(s) = slot.as_ref().filter(|s| s.from == from) {
            return Ok(s.address.clone());
        }
        slot.take();
        let mut child = core_with(&opts, &["viewer", "--json"])
            .env("STOP_ON_STDIN_CLOSE", "1")
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()
            .map_err(|e| e.to_string())?;
        let (Some(hold), Some(out)) = (child.stdin.take(), child.stdout.take()) else { return Err("it didn't start".into()) };
        let (id, mut lines) = (child.id(), BufReader::new(out).lines());
        let said = lines.by_ref().map_while(Result::ok).find_map(|l| address_in(&l));
        let a = app.clone();
        std::thread::spawn(move || {
            lines.map_while(Result::ok).for_each(drop);
            let _ = child.wait();
            // Not when it was told to end.
            let state = a.state::<Viewer>();
            let mut slot = state.0.lock().unwrap();
            if slot.as_ref().is_some_and(|s| s.id == id) {
                slot.take();
                let _ = a.emit("viewer-ended", ());
            }
        });
        let (address, kept) = said.ok_or("it stopped unexpectedly")?;
        *slot = Some(Served { _hold: hold, id, from, output: opts.output().into(), address: address.clone(), kept });
        Ok(address)
    })
    .await?
}

fn address_in(line: &str) -> Option<(String, PathBuf)> {
    let v: serde_json::Value = serde_json::from_str(line).ok()?;
    let at = v["message"].as_str().filter(|a| v["type"] == "viewer" && a.starts_with("http://127.0.0.1:"))?;
    Some((at.into(), v["phase"].as_str().unwrap_or("").into()))
}

#[tauri::command]
pub fn close_viewer(viewer: State<Viewer>) {
    viewer.close();
}

/// Whether a drive has videos to watch.
#[tauri::command]
pub async fn has_videos(output: String, stamp: String) -> Result<bool, String> {
    off_main(move || {
        let start = format!("{stamp}__");
        is_stamp(&stamp)
            && std::fs::read_dir(Path::new(&output).join(&stamp)).is_ok_and(|d| {
                d.flatten().any(|e| e.file_name().to_str().is_some_and(|n| n.starts_with(&start) && n.ends_with(".mp4")))
            })
    })
    .await
}

/// The file the page names: `media/DRIVE/FILE`, one of the shown drive's, or `media/clips/KEY/FILE`.
fn file_of(named: &str, stamp: &str, output: &Path, kept: &Path) -> Option<PathBuf> {
    let decoded = percent_decoded(named)?;
    let parts: Vec<&str> = decoded.split('/').collect();
    if parts.iter().any(|p| p.is_empty() || p.starts_with('.') || p.contains(['\\', ':'])) {
        return None;
    }
    match parts[..] {
        ["media", drive, file] if drive == stamp && is_stamp(stamp) => Some(output.join(drive).join(file)),
        ["media", "clips", key, file] => Some(kept.join("clips").join(key).join(file)),
        _ => None,
    }
}

fn percent_decoded(s: &str) -> Option<String> {
    let (b, mut out, mut i) = (s.as_bytes(), Vec::new(), 0);
    while i < b.len() {
        if b[i] == b'%' {
            out.push(u8::from_str_radix(s.get(i + 1..i + 3)?, 16).ok()?);
            i += 3;
        } else {
            out.push(b[i]);
            i += 1;
        }
    }
    String::from_utf8(out).ok()
}

/// Open, show or save a file of the viewer's page.
#[tauri::command]
pub async fn viewer_file(window: WebviewWindow, viewer: State<'_, Viewer>, what: String, file: String, stamp: String) -> Result<(), String> {
    let path = {
        let slot = viewer.0.lock().unwrap();
        slot.as_ref().and_then(|s| file_of(&file, &stamp, &s.output, &s.kept)).ok_or("that isn't one of this drive's files")?
    };
    let p = path.clone();
    if !off_main(move || p.is_file()).await? {
        return Err("the file isn't there any more".into());
    }
    match what.as_str() {
        "open" => browse_path(&path),
        "reveal" => show_file(&path),
        "save" => {
            let (tx, rx) = std::sync::mpsc::channel();
            let name = path.file_name().unwrap_or_default().to_string_lossy().into_owned();
            window.dialog().file().set_parent(&window).set_file_name(name).save_file(move |to| {
                let _ = tx.send(to);
            });
            let to = off_main(move || rx.recv().ok().flatten()).await?;
            if let Some(to) = to.and_then(|t| t.into_path().ok()) {
                off_main(move || copy_whole(&path, &to)).await?.map_err(|e| format!("it couldn't be saved: {e}"))?;
            }
        }
        _ => return Err("that can't be done with it".into()),
    }
    Ok(())
}

/// The one that is there already is replaced only once the copy is complete.
fn copy_whole(from: &Path, to: &Path) -> std::io::Result<()> {
    let mut part = to.as_os_str().to_os_string();
    part.push(".part");
    let r = std::fs::copy(from, &part).and_then(|_| std::fs::rename(&part, to));
    if r.is_err() {
        let _ = std::fs::remove_file(&part);
    }
    r
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_this_drives_files() {
        let (out, kept, stamp) = (Path::new("out"), Path::new("kept"), "2026-01-02_03-04-05");
        let of = |n: &str| file_of(n, stamp, out, kept);
        assert_eq!(of("media/2026-01-02_03-04-05/2026-01-02_03-04-05__combined%20(2).mp4"), Some(out.join(stamp).join("2026-01-02_03-04-05__combined (2).mp4")));
        assert_eq!(of("media/clips/abc/Clip.mp4"), Some(kept.join("clips").join("abc").join("Clip.mp4")));
        for bad in ["media/2026-01-03_00-00-00/a.mp4", "media/2026-01-02_03-04-05/../x", "media/2026-01-02_03-04-05/..%2Fx", "media/2026-01-02_03-04-05/..%5Cx",
            "media/2026-01-02_03-04-05/a%5C..%5Cb", "media/clips/C:/x", "media/clips//x", "/etc/passwd", "media/2026-01-02_03-04-05/%zz", "media/clips/%"] {
            assert_eq!(of(bad), None, "{bad}");
        }
    }

    #[test]
    fn hears_the_address() {
        let a = address_in(r#"{"type":"viewer","message":"http://127.0.0.1:4100/KEY/","phase":"/c/viewer"}"#);
        assert_eq!(a, Some(("http://127.0.0.1:4100/KEY/".into(), "/c/viewer".into())));
        assert_eq!(address_in(r#"{"type":"viewer","message":"http://example.com/"}"#), None);
        assert_eq!(address_in(r#"{"type":"log","message":"http://127.0.0.1:1/"}"#), None);
    }

    #[test]
    fn a_copy_is_whole_or_not_there() {
        let d = std::env::temp_dir().join(format!("comma-sync-test-copy-{}", std::process::id()));
        std::fs::create_dir_all(&d).unwrap();
        std::fs::write(d.join("a"), "new").unwrap();
        std::fs::write(d.join("b"), "old").unwrap();
        copy_whole(&d.join("a"), &d.join("b")).unwrap();
        assert_eq!(std::fs::read(d.join("b")).unwrap(), b"new");
        assert!(copy_whole(&d.join("none"), &d.join("b")).is_err());
        assert_eq!(std::fs::read(d.join("b")).unwrap(), b"new");
        assert_eq!(std::fs::read_dir(&d).unwrap().count(), 2);
        std::fs::remove_dir_all(&d).unwrap();
    }
}
