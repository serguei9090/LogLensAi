mod bridge;
mod sidecar;

use sidecar::SidecarManager;
use tauri::Manager;

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
  tauri::Builder::default()
    .plugin(tauri_plugin_shell::init())
    .plugin(tauri_plugin_dialog::init())
    .plugin(tauri_plugin_mcp_bridge::init())
    .manage(SidecarManager::new())
    .invoke_handler(tauri::generate_handler![
      bridge::dispatch_sidecar,
      bridge::get_sidecar_token
    ])
    .setup(|app| {
      let manager = app.state::<SidecarManager>();
      manager.spawn(app.handle())?;
      if let Some(window) = app.get_webview_window("main") {
        let _ = window.show();
        let _ = window.set_focus();
      }
      Ok(())
    })
    .run(tauri::generate_context!())
    .expect("error while running tauri application");
}
