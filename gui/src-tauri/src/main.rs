// Comma Sync GUI (Tauri): the Linux and Windows app. The work is done by the `comma-sync`
// core; this side runs it, streams what it says to the windows, and does the few things a
// web page can't (folders, tray, notifications, opening at login).
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod jobs;
mod sizes;
mod system;

use std::sync::atomic::{AtomicBool, Ordering};

use tauri::menu::{Menu, MenuItem, PredefinedMenuItem};
use tauri::tray::{TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Emitter, Manager, State, WebviewUrl, WebviewWindow, WebviewWindowBuilder, WindowEvent};
use tauri_plugin_dialog::{DialogExt, MessageDialogButtons, MessageDialogKind};

const TRAY: &str = "tray";

#[derive(Default)]
struct Ui {
    /// Closing the main window hides it: the tray icon brings it back.
    tray_on: AtomicBool,
    /// The "a sync is still running" question is on screen.
    asking: AtomicBool,
    tray_items: std::sync::Mutex<Option<TrayItems>>,
}

struct TrayItems {
    status: MenuItem<tauri::Wry>,
    sync: MenuItem<tauri::Wry>,
    stop: MenuItem<tauri::Wry>,
}

pub fn app_name(app: &AppHandle) -> String {
    app.config().product_name.clone().unwrap_or_else(|| "Comma Sync".into())
}

/// The version the way it's named on GitHub: 2.0, not 2.0.0, which is what Cargo needs.
fn shown_version(full: &str) -> String {
    match full.strip_suffix(".0") {
        Some(short) if short.contains('.') => short.into(),
        _ => full.into(),
    }
}

/// What the pages need to know about this computer and this build.
#[tauri::command]
fn about(app: AppHandle) -> serde_json::Value {
    let videos = app.path().video_dir().or_else(|_| app.path().home_dir().map(|h| h.join("Videos")));
    serde_json::json!({
        "os": std::env::consts::OS,
        "name": app_name(&app),
        "version": shown_version(&app.package_info().version.to_string()),
        "sep": std::path::MAIN_SEPARATOR.to_string(),
        "defaultOut": videos.map(|v| v.join("Comma Footage").to_string_lossy().into_owned()).unwrap_or_default(),
    })
}

// ---- windows -------------------------------------------------------------------

fn show(w: &WebviewWindow) {
    let _ = w.show();
    let _ = w.unminimize();
    let _ = w.set_focus();
}

fn show_main(app: &AppHandle) {
    if let Some(w) = app.get_webview_window("main") {
        show(&w);
    }
}

/// The main window, as tauri.conf.json has it, at the size it was left at.
fn open_main(app: &AppHandle) -> tauri::Result<()> {
    let conf = app.config().app.windows[0].clone();
    let size = sizes::opening(app, &conf.label, (conf.width, conf.height), (conf.min_width.unwrap_or(0.0), conf.min_height.unwrap_or(0.0)));
    WebviewWindowBuilder::from_config(app, &conf)?.inner_size(size.width, size.height).maximized(size.maximized).build()?;
    Ok(())
}

/// Open the list of drives or the settings, or bring it forward. Async because making a
/// window from a sync command deadlocks on Windows.
#[tauri::command]
async fn open_window(app: AppHandle, name: String) -> Result<(), String> {
    if let Some(w) = app.get_webview_window(&name) {
        show(&w);
        let _ = app.emit(&format!("{name}-shown"), ());
        return Ok(());
    }
    let (page, title, size, min): (_, _, (f64, f64), (f64, f64)) = match name.as_str() {
        "drives" => ("drives.html", "Drives", (820.0, 660.0), (720.0, 440.0)),
        // Its longest page (Sync) fits without scrolling.
        "settings" => ("settings.html", "Settings", (660.0, 760.0), (460.0, 360.0)),
        _ => return Err("no such window".into()),
    };
    let size = sizes::opening(&app, &name, size, min);
    WebviewWindowBuilder::new(&app, &name, WebviewUrl::App(page.into()))
        .title(format!("{title} - {}", app_name(&app)))
        .inner_size(size.width, size.height)
        .min_inner_size(min.0, min.1)
        .maximized(size.maximized)
        .build()
        .map(|_| ())
        .map_err(|e| e.to_string())
}

#[tauri::command]
fn show_main_window(app: AppHandle) {
    show_main(&app);
}

#[tauri::command]
fn close_window(window: WebviewWindow) {
    let _ = window.close();
}

/// Light or dark title bars to match the page (Windows; elsewhere the desktop decides).
#[tauri::command]
fn set_appearance(app: AppHandle, theme: String) {
    #[cfg(target_os = "windows")]
    app.set_theme(match theme.as_str() {
        "light" => Some(tauri::Theme::Light),
        "dark" => Some(tauri::Theme::Dark),
        _ => None,
    });
    let _ = (app, theme);
}

/// Progress on the taskbar icon, where the desktop has that. None clears it.
#[tauri::command]
fn taskbar(app: AppHandle, running: bool, percent: Option<u64>) {
    use tauri::window::{ProgressBarState, ProgressBarStatus as S};
    if let Some(w) = app.get_webview_window("main") {
        let status = match (running, percent) {
            (false, _) => S::None,
            (true, Some(_)) => S::Normal,
            (true, None) => S::Indeterminate,
        };
        let _ = w.set_progress_bar(ProgressBarState { status: Some(status), progress: percent.map(|p| p.min(100)) });
    }
}

// ---- questions -----------------------------------------------------------------

/// Open the native folder picker.
///
/// Async and callback-based on purpose. A sync command runs on the main thread, and the
/// dialog plugin's `blocking_*` helpers ask the main thread to put the dialog up and wait
/// for it, so calling one from a sync command froze the whole app on Linux.
#[tauri::command]
async fn pick_folder(window: WebviewWindow, start: String) -> Option<String> {
    let (tx, rx) = std::sync::mpsc::channel();
    let mut dialog = window.dialog().file().set_parent(&window);
    if std::path::Path::new(&start).is_dir() {
        dialog = dialog.set_directory(&start);
    }
    dialog.pick_folder(move |folder| {
        let _ = tx.send(folder);
    });
    wait_for(rx).await.flatten().map(|p| p.to_string())
}

/// Tell or ask the user something. With no `cancel` label there is only the one button.
/// Returns whether the first button was pressed.
#[tauri::command]
async fn ask(window: WebviewWindow, title: String, body: String, ok: String, cancel: Option<String>) -> bool {
    let (tx, rx) = std::sync::mpsc::channel();
    let buttons = match cancel {
        Some(c) => MessageDialogButtons::OkCancelCustom(ok, c),
        None => MessageDialogButtons::OkCustom(ok),
    };
    window.dialog().message(body).title(title).buttons(buttons).parent(&window).show(move |yes| {
        let _ = tx.send(yes);
    });
    wait_for(rx).await.unwrap_or(false)
}

/// Waits on a blocking-pool thread, so neither the main thread nor an async worker is held.
async fn wait_for<T: Send + 'static>(rx: std::sync::mpsc::Receiver<T>) -> Option<T> {
    tauri::async_runtime::spawn_blocking(move || rx.recv().ok()).await.ok().flatten()
}

// ---- tray ----------------------------------------------------------------------

/// Show or remove the tray icon. An error says why there can't be one.
#[tauri::command]
fn set_tray(app: AppHandle, ui: State<Ui>, on: bool) -> Result<(), String> {
    if !on {
        ui.tray_on.store(false, Ordering::SeqCst);
        *ui.tray_items.lock().unwrap() = None;
        let _ = app.remove_tray_by_id(TRAY);
        show_main(&app); // never leave the app running with no way to reach it
        return Ok(());
    }
    if ui.tray_on.load(Ordering::SeqCst) {
        return Ok(());
    }
    // On Linux the tray library is looked for only now, and it panics when it's missing.
    let made = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| build_tray(&app)));
    match made {
        Ok(Ok(items)) => {
            *ui.tray_items.lock().unwrap() = Some(items);
            ui.tray_on.store(true, Ordering::SeqCst);
            Ok(())
        }
        Ok(Err(e)) => Err(e.to_string()),
        Err(_) => Err("this system has no tray library (on Debian and Ubuntu: libayatana-appindicator3-1)".into()),
    }
}

fn build_tray(app: &AppHandle) -> tauri::Result<TrayItems> {
    let status = MenuItem::with_id(app, "status", "Nothing running", false, None::<&str>)?;
    let sync = MenuItem::with_id(app, "sync", "Sync New", true, None::<&str>)?;
    let stop = MenuItem::with_id(app, "stop", "Stop", false, None::<&str>)?;
    let menu = Menu::with_items(
        app,
        &[
            &status,
            &PredefinedMenuItem::separator(app)?,
            &sync,
            &stop,
            &MenuItem::with_id(app, "drives", "Index Drives", true, None::<&str>)?,
            &MenuItem::with_id(app, "footage", "Open Footage Folder", true, None::<&str>)?,
            &PredefinedMenuItem::separator(app)?,
            &MenuItem::with_id(app, "open", format!("Open {}", app_name(app)), true, None::<&str>)?,
            &MenuItem::with_id(app, "settings", "Settings…", true, None::<&str>)?,
            &PredefinedMenuItem::separator(app)?,
            &MenuItem::with_id(app, "quit", "Quit", true, None::<&str>)?,
        ],
    )?;
    let mut tray = TrayIconBuilder::with_id(TRAY)
        .menu(&menu)
        .show_menu_on_left_click(cfg!(not(target_os = "windows")))
        .tooltip(app_name(app))
        .on_menu_event(|app, e| match e.id().as_ref() {
            "open" => show_main(app),
            "quit" => request_quit(app),
            // The main page decides: it knows the settings and what is running.
            other => {
                let _ = app.emit_to("main", "tray", other.to_string());
            }
        })
        .on_tray_icon_event(|tray, e| {
            if let TrayIconEvent::DoubleClick { .. } = e {
                show_main(tray.app_handle());
            }
        });
    if let Some(icon) = app.default_window_icon() {
        tray = tray.icon(icon.clone());
    }
    tray.build(app)?;
    Ok(TrayItems { status, sync, stop })
}

#[tauri::command]
fn tray_status(app: AppHandle, ui: State<Ui>, text: String, running: bool) {
    if let Some(items) = ui.tray_items.lock().unwrap().as_ref() {
        let _ = items.status.set_text(&text);
        let _ = items.sync.set_enabled(!running);
        let _ = items.stop.set_enabled(running);
    }
    if let Some(t) = app.tray_by_id(TRAY) {
        let _ = t.set_tooltip(Some(format!("{}: {text}", app_name(&app))));
    }
}

// ---- quitting ------------------------------------------------------------------

/// Quit, asking first if a sync is running.
fn request_quit(app: &AppHandle) {
    if !app.state::<jobs::Jobs>().running() {
        sizes::keep(app);
        app.exit(0);
        return;
    }
    if app.state::<Ui>().asking.swap(true, Ordering::SeqCst) {
        return; // already asked
    }
    show_main(app);
    let a = app.clone();
    let mut question = app
        .dialog()
        .message("Quitting stops it. Everything already downloaded or rendered is kept, and the next sync picks up the rest.")
        .title("A sync is still running")
        .kind(MessageDialogKind::Warning)
        .buttons(MessageDialogButtons::OkCancelCustom("Stop and Quit".into(), "Keep Running".into()));
    if let Some(w) = app.get_webview_window("main") {
        question = question.parent(&w);
    }
    question.show(move |yes| {
        a.state::<Ui>().asking.store(false, Ordering::SeqCst);
        if yes {
            std::thread::spawn(move || {
                // So the page takes what follows as a stop, not as a sync that finished.
                let _ = a.emit("core-stopping", ());
                a.state::<jobs::Jobs>().stop_and_wait();
                sizes::keep(&a);
                a.exit(0);
            });
        }
    });
}

#[tauri::command]
fn quit(app: AppHandle) {
    request_quit(&app);
}

fn main() {
    let mut builder = tauri::Builder::default()
        // First, so a second copy hands over to this one before doing anything else.
        .plugin(tauri_plugin_single_instance::init(|app, _, _| show_main(app)))
        .plugin(tauri_plugin_dialog::init());
    #[cfg(target_os = "windows")]
    {
        builder = builder.plugin(tauri_plugin_notification::init());
    }
    builder = builder.manage(jobs::Jobs::default()).manage(Ui::default()).manage(sizes::Sizes::default());
    builder
        .setup(|app| {
            // Before any window, and so before anything that runs ffmpeg.
            if let Ok(dir) = app.path().resource_dir() {
                system::use_bundled_ffmpeg(&dir.join("ffmpeg"));
            }
            Ok(open_main(app.handle())?)
        })
        .on_window_event(|window, event| {
            if let WindowEvent::Resized(_) = event {
                if let Some(w) = window.app_handle().get_webview_window(window.label()) {
                    sizes::resized(w);
                }
            }
            if let WindowEvent::CloseRequested { api, .. } = event {
                sizes::keep(window.app_handle());
                let app = window.app_handle();
                match window.label() {
                    "main" => {
                        api.prevent_close();
                        if app.state::<Ui>().tray_on.load(Ordering::SeqCst) {
                            let _ = window.hide();
                        } else {
                            request_quit(app);
                        }
                    }
                    // Kept, hidden: a scan it started carries on, and its list is there next time.
                    "drives" => {
                        api.prevent_close();
                        let _ = window.hide();
                    }
                    _ => {}
                }
            }
        })
        .invoke_handler(tauri::generate_handler![
            about,
            open_window,
            show_main_window,
            close_window,
            set_appearance,
            taskbar,
            pick_folder,
            ask,
            set_tray,
            tray_status,
            quit,
            jobs::start_job,
            jobs::cancel_job,
            jobs::job_running,
            jobs::scan_drives,
            jobs::comma_pictures,
            jobs::comma_here,
            jobs::nvidia_cards,
            jobs::video_format,
            jobs::check_update,
            jobs::switch_live,
            jobs::open_trip_map,
            jobs::map_regions,
            jobs::map_updates,
            jobs::get_maps,
            jobs::stop_maps,
            jobs::drop_maps,
            jobs::update_support,
            jobs::install_update,
            system::open_url,
            system::reveal_drive,
            system::open_footage,
            system::show_logs,
            system::thumbnail,
            system::tools,
            system::folder_status,
            system::folder_space,
            system::battery,
            system::notify,
            system::login_item,
            system::set_login_item,
        ])
        .run(tauri::generate_context!())
        .expect("error while running Comma Sync");
}

#[cfg(test)]
mod tests {
    #[test]
    fn versions_are_short() {
        for (full, short) in [("2.0.0", "2.0"), ("2.1.0", "2.1"), ("2.0.1", "2.0.1"), ("2.0", "2.0")] {
            assert_eq!(super::shown_version(full), short);
        }
    }
}
