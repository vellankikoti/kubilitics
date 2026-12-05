// Prevents additional console window on Windows in release
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

// Compile-time safety: release builds must never enable the devtools Cargo
// feature. If someone ever flips it on in Cargo.toml, the release build will
// fail loudly instead of silently shipping the WebView inspector to users.
#[cfg(all(not(debug_assertions), feature = "devtools"))]
compile_error!("the 'devtools' Cargo feature must not be enabled in release builds");

use tauri::{Emitter, Manager, RunEvent};

mod ai_config;
mod backend_ports;
mod commands;
mod menu;
mod profile;
mod secure_store;
mod sidecar;
mod tray;

fn main() {
    tauri::Builder::default()
        .plugin(tauri_plugin_shell::init())
        .plugin(tauri_plugin_fs::init())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_updater::Builder::new().build())
        .plugin(tauri_plugin_process::init())
        .invoke_handler(tauri::generate_handler![
            commands::read_kubeconfig,
            commands::get_kubeconfig_info,
            commands::switch_context,
            commands::validate_kubeconfig,
            commands::auto_detect_kubeconfig,
            commands::browse_for_kubeconfig,
            commands::save_topology_export,
            commands::open_in_system_editor,
            commands::reveal_in_file_manager,
            commands::get_recent_exports,
            commands::get_app_data_dir,
            commands::select_kubeconfig_file,
            commands::get_selected_contexts,
            commands::save_selected_contexts,
            commands::is_first_launch,
            commands::mark_first_launch_complete,
            commands::save_custom_kubeconfig_path,
            commands::get_custom_kubeconfig_path,
            commands::encrypt_kubeconfig,
            commands::decrypt_kubeconfig,
            commands::save_encrypted_kubeconfig,
            commands::load_encrypted_kubeconfig,
            commands::check_connectivity,
            commands::get_analytics_consent,
            commands::set_analytics_consent,
            commands::has_analytics_consent_been_asked,
            // Auto-updates handled by tauri-plugin-updater (not custom commands)
            commands::get_desktop_info,
            commands::restart_sidecar,
            commands::is_kcli_sidecar_available,
            sidecar::get_backend_status,
            sidecar::get_backend_url,
            sidecar::get_brain_status,
            sidecar::get_brain_url,
            sidecar::restart_brain,
            // Phase 2 / Blocker C — AI settings keychain round-trip
            ai_config::save_ai_config,
            ai_config::load_ai_config,
            ai_config::test_llm_connection,
            ai_config::detect_available_providers,
            ai_config::list_ollama_models,
            ai_config::get_budget_status,
            ai_config::reset_budget,
            // Phase 3 — Profile management
            profile::commands::list_profiles,
            profile::commands::get_active_profile,
            profile::commands::save_profile,
            profile::commands::update_profile,
            profile::commands::delete_profile,
            profile::commands::activate_profile,
            profile::commands::test_profile,
        ])
        .setup(|app| {
            let handle = app.handle().clone();

            // Native menu (R1.4): File, Edit, View, Help
            if let Ok(menu) = menu::build_app_menu(&handle) {
                let _ = app.set_menu(menu.clone());
                app.on_menu_event(move |app_handle, event| {
                    match event.id().0.as_str() {
                        "refresh" => {
                            let _ = app_handle.emit("menu-refresh", ());
                        }
                        "reload" | "force_reload" => {
                            // Reload the main webview window. Force reload cache-busts the
                            // top-level HTML so a stale HMR module cannot stick around, but
                            // preserves existing query params and hash (URL state like tabs,
                            // filters, pagination, returnUrl is encoded there and shouldn't
                            // be nuked by a reload).
                            if let Some(window) = app_handle.get_webview_window("main") {
                                let script = if event.id().0.as_str() == "force_reload" {
                                    "(function(){var u=new URL(location.href);u.searchParams.set('_',Date.now());location.href=u.toString();})()"
                                } else {
                                    "window.location.reload()"
                                };
                                let _ = window.eval(script);
                            }
                        }
                        "docs" => {
                            let _ = app_handle.emit("menu-docs", ());
                        }
                        "about" => {
                            let _ = app_handle.emit("menu-about", ());
                        }
                        _ => {}
                    }
                });
            }
            // Start Go backend sidecar
            sidecar::start_backend(&handle)?;

            // Start kubilitics-ai-server (brain) sidecar — non-fatal if the
            // binary isn't bundled; AI just shows "unavailable" in that case.
            if let Err(e) = sidecar::start_brain(&handle) {
                eprintln!("Brain sidecar start failed: {:#}", e);
            }
            
            // Setup system tray
            if let Err(e) = tray::setup_system_tray(&handle) {
                eprintln!("Failed to setup system tray: {}", e);
            }
            
            // Configure window to minimize to tray instead of closing
            if let Some(window) = app.get_webview_window("main") {
                let window_clone = window.clone();
                window.on_window_event(move |event| {
                    if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                        // Hide window instead of closing
                        window_clone.hide().unwrap();
                        api.prevent_close();
                    }
                });
            }

            // Phase 3 — Profile store: run migration once, then register
            // ProfileStore so the 7 profile commands can access it.
            // Cold-start activation: spawn a background task that waits
            // for the brain's /health and re-hot-wires the active profile
            // (if any). Without this, a Tauri restart leaves the brain
            // empty even though the journal says "<X> is active" — chat
            // panel pill would lie about readiness.
            {
                use crate::profile::commands::{cold_start_activate, ProfileStore};
                use crate::profile::journal::Journal;

                let journal_path = Journal::default_path();
                let desktop_yaml = journal_path.parent()
                    .map(|p| p.join("config.yaml"))
                    .unwrap_or_default();
                let backend_overrides = dirs::home_dir()
                    .unwrap_or_default()
                    .join(".kubilitics")
                    .join("ai-overrides.yaml");
                match crate::profile::migration::migrate(&journal_path, &desktop_yaml, &backend_overrides) {
                    Ok(report) => println!("profile migration: {:?}", report),
                    Err(e) => eprintln!("profile migration failed: {}", e),
                }
                match ProfileStore::new(journal_path.clone()) {
                    Ok(store) => { app.manage(store); }
                    Err(e) => eprintln!("profile store init failed: {}", e),
                }
                // Spawn cold-start activation. Best-effort, non-blocking.
                tauri::async_runtime::spawn(cold_start_activate(journal_path, app.app_handle().clone()));
            }

            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("error while building tauri application")
        .run(|app_handle, event| {
            // ROOT CAUSE E: Stop backend sidecar cleanly on any app exit (Force Quit, cmd+Q,
            // tray Quit). Without this the Go process becomes an orphan after the Tauri shell dies.
            if let RunEvent::Exit = event {
                if let Some(manager) = app_handle.try_state::<std::sync::Arc<sidecar::BackendManager>>() {
                    tauri::async_runtime::block_on(manager.stop());
                }
                if let Some(brain) = app_handle.try_state::<std::sync::Arc<sidecar::BrainManager>>() {
                    tauri::async_runtime::block_on(brain.stop());
                }
            }

            // Reopen fires when macOS's NSApplicationDelegate gets
            // applicationShouldHandleReopen — the dock-icon click used to
            // reactivate a backgrounded app, which is exactly what happens
            // after the system wakes from sleep. The window-close handler
            // above hides (rather than closes) the main window, so without
            // this arm there was NO code path that showed/focused it again
            // via the dock: the app looked "open" (process alive, dock
            // icon present) but the window never reappeared until the user
            // quit and relaunched. Mirrors the tray click handler's
            // show()+set_focus() in tray.rs.
            #[cfg(target_os = "macos")]
            if let RunEvent::Reopen { .. } = event {
                if let Some(window) = app_handle.get_webview_window("main") {
                    let _ = window.show();
                    let _ = window.set_focus();
                }
            }
        });
}
