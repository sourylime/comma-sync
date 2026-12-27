// The windows open at the size they were left at, also after an update. The Mac does this by
// itself; here it is kept in windows.json, next to the app's other settings.
use std::collections::BTreeMap;
use std::path::PathBuf;
use std::sync::Mutex;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use tauri::{AppHandle, Manager, WebviewWindow};

#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Serialize)]
pub struct Size {
    pub width: f64, // in logical pixels, without the frame
    pub height: f64,
    #[serde(default)]
    pub maximized: bool,
}

type All = BTreeMap<String, Size>;

#[derive(Default)]
pub struct Sizes(Mutex<Kept>);

#[derive(Default)]
struct Kept {
    all: Option<All>, // read on first use
    resizes: u64,
}

fn file(app: &AppHandle) -> Option<PathBuf> {
    app.path().app_config_dir().ok().map(|d| d.join("windows.json"))
}

fn read(app: &AppHandle) -> All {
    file(app).and_then(|f| std::fs::read(f).ok()).and_then(|b| serde_json::from_slice(&b).ok()).unwrap_or_default()
}

/// The size to open a window at: as it was left, or `usual`, and no larger than the screen,
/// which may be another one by now.
pub fn opening(app: &AppHandle, name: &str, usual: (f64, f64), min: (f64, f64)) -> Size {
    let left = app.state::<Sizes>().0.lock().unwrap().all.get_or_insert_with(|| read(app)).get(name).copied();
    let screen = app.primary_monitor().ok().flatten().map(|m| {
        let s = m.size().to_logical::<f64>(m.scale_factor());
        (s.width, s.height)
    });
    fit(left, usual, min, screen)
}

fn fit(left: Option<Size>, usual: (f64, f64), min: (f64, f64), screen: Option<(f64, f64)>) -> Size {
    let s = left
        .filter(|s| s.width.is_finite() && s.height.is_finite() && s.width > 0.0 && s.height > 0.0)
        .unwrap_or(Size { width: usual.0, height: usual.1, maximized: false });
    // On a screen it fits on, a size someone chose is right as it is. Any other leaves some room for
    // panels and the title bar.
    let room = if left.is_some_and(|l| screen.is_some_and(|(_, h)| l.height < h)) { 0.0 } else { 110.0 };
    let (w, h) = screen.map_or((s.width, s.height), |(w, h)| (s.width.min(w), s.height.min(h - room)));
    Size { width: w.max(min.0), height: h.max(min.1), maximized: s.maximized }
}

/// A window was resized. Its size is written down once it stops changing.
pub fn resized(window: WebviewWindow) {
    let app = window.app_handle().clone();
    let count = |new: u64| {
        let state = app.state::<Sizes>();
        let mut kept = state.0.lock().unwrap();
        kept.resizes += new;
        kept.resizes
    };
    let now = count(1);
    let app = app.clone();
    std::thread::spawn(move || {
        std::thread::sleep(Duration::from_millis(600));
        if app.state::<Sizes>().0.lock().unwrap().resizes == now {
            keep(&app);
        }
    });
}

/// Write down the sizes the open windows have now.
pub fn keep(app: &AppHandle) {
    // Asked before the lock is taken: the answers come from the main thread, which may want it.
    let now: Vec<(String, Size)> = app.webview_windows().into_iter().filter_map(|(name, w)| Some((name, measure(&w)?))).collect();
    let state = app.state::<Sizes>();
    let mut kept = state.0.lock().unwrap();
    let all = kept.all.get_or_insert_with(|| read(app));
    if !update(all, now) {
        return;
    }
    if let (Some(f), Ok(text)) = (file(app), serde_json::to_vec_pretty(all)) {
        let part = f.with_extension("part");
        let _ = f.parent().map(std::fs::create_dir_all);
        let _ = std::fs::write(&part, text).and_then(|_| std::fs::rename(&part, &f));
    }
}

fn measure(w: &WebviewWindow) -> Option<Size> {
    if !w.is_visible().ok()? || w.is_minimized().ok()? || w.is_fullscreen().ok()? {
        return None;
    }
    let s = w.inner_size().ok()?.to_logical::<f64>(w.scale_factor().ok()?);
    Some(Size { width: s.width.round(), height: s.height.round(), maximized: w.is_maximized().ok()? })
}

/// Returns whether anything is different. A maximized window keeps the size it had before, which
/// is what it goes back to.
fn update(all: &mut All, now: Vec<(String, Size)>) -> bool {
    let before = all.clone();
    for (name, s) in now {
        if s.width < 1.0 || s.height < 1.0 {
            continue;
        }
        match all.get_mut(&name) {
            Some(old) if s.maximized => old.maximized = true,
            _ => {
                all.insert(name, s);
            }
        }
    }
    *all != before
}

#[cfg(test)]
mod tests {
    use super::*;

    fn size(width: f64, height: f64, maximized: bool) -> Size {
        Size { width, height, maximized }
    }

    #[test]
    fn opens_as_it_was_left() {
        let (usual, min, screen) = ((960.0, 640.0), (640.0, 580.0), Some((1920.0, 1080.0)));
        assert_eq!(fit(None, usual, min, screen), size(960.0, 640.0, false));
        assert_eq!(fit(Some(size(1200.0, 900.0, false)), usual, min, screen), size(1200.0, 900.0, false));
        assert_eq!(fit(Some(size(1200.0, 900.0, true)), usual, min, screen), size(1200.0, 900.0, true));
        assert_eq!(fit(Some(size(1200.0, 1040.0, false)), usual, min, screen), size(1200.0, 1040.0, false));
        assert_eq!(fit(None, (660.0, 760.0), min, Some((1366.0, 768.0))), size(660.0, 658.0, false));
        // A smaller screen than last time, a damaged file, and no screen to ask about.
        assert_eq!(fit(Some(size(2500.0, 1300.0, false)), usual, min, Some((1280.0, 800.0))), size(1280.0, 690.0, false));
        assert_eq!(fit(Some(size(-5.0, 3.0, false)), usual, min, screen), size(960.0, 640.0, false));
        assert_eq!(fit(Some(size(10.0, 10.0, false)), usual, min, None), size(640.0, 580.0, false));
    }

    #[test]
    fn a_maximized_window_keeps_its_own_size() {
        let mut all = All::new();
        assert!(update(&mut all, vec![("main".into(), size(1000.0, 700.0, false))]));
        assert!(!update(&mut all, vec![("main".into(), size(1000.0, 700.0, false))]));
        assert!(update(&mut all, vec![("main".into(), size(1920.0, 1040.0, true))]));
        assert_eq!(all["main"], size(1000.0, 700.0, true));
        assert!(!update(&mut all, vec![("main".into(), size(0.0, 0.0, false))]));
        assert!(update(&mut all, vec![("main".into(), size(1000.0, 700.0, false))]));
        assert_eq!(all["main"], size(1000.0, 700.0, false));
    }
}
