use std::process::{Child, Command, Stdio};
use std::io::{Write, BufReader, BufRead};
use std::sync::{Arc, Mutex};
use tauri::AppHandle;
use tauri_plugin_shell::ShellExt;

pub struct SidecarManager {
    child: Arc<Mutex<Option<Child>>>,
    api_token: Arc<Mutex<Option<String>>>,
}

fn generate_api_token() -> Result<String, String> {
    let mut bytes = [0u8; 32];
    getrandom::getrandom(&mut bytes)
        .map_err(|e| format!("Failed to generate sidecar API token: {}", e))?;
    Ok(bytes.iter().map(|b| format!("{:02x}", b)).collect())
}

impl SidecarManager {
    pub fn new() -> Self {
        Self {
            child: Arc::new(Mutex::new(Option::None)),
            api_token: Arc::new(Mutex::new(Option::None)),
        }
    }

    pub fn get_api_token(&self, app: &AppHandle) -> Result<String, String> {
        if let Some(token) = self.api_token.lock().unwrap().clone() {
            return Ok(token);
        }
        self.spawn(app)?;
        self.api_token
            .lock()
            .unwrap()
            .clone()
            .ok_or_else(|| "Sidecar API token unavailable".to_string())
    }

    pub fn spawn(&self, app: &AppHandle) -> Result<(), String> {
        let mut child_guard = self.child.lock().unwrap();
        if child_guard.is_some() {
            return Ok(());
        }

        let token = generate_api_token()?;

        // Determine if we are in dev mode or prod
        // In dev: run fresh Go source (go run ./cmd/sidecar) so code changes are always live
        // In prod: sidecar binary (Tauri sidecar)
        let mut cmd = if cfg!(debug_assertions) {
            let mut c = Command::new("go");
            c.current_dir("../backend-go")
                .arg("run")
                .arg("./cmd/sidecar")
                .arg("--stdio")
                .arg("--with-http")
                .arg("--db")
                .arg("../loglens.duckdb");
            c
        } else {
            // Production: Use Tauri sidecar binary
            // This requires sidecar configuration in tauri.conf.json
            app.shell().sidecar("sidecar").map_err(|e| e.to_string())?.into()
        };

        let child = cmd
            .env("LOGLENS_API_TOKEN", &token)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::inherit())
            .spawn()
            .map_err(|e| format!("Failed to spawn sidecar (CWD: {:?}): {}", std::env::current_dir(), e))?;

        *child_guard = Some(child);
        *self.api_token.lock().unwrap() = Some(token);
        Ok(())
    }

    pub fn send_request(&self, app: &AppHandle, request: &str) -> Result<String, String> {
        let mut child_guard = self.child.lock().unwrap();

        // 1. Check if child is alive, if not try to re-spawn
        let mut is_dead = true;
        if let Some(child) = child_guard.as_mut() {
            if let Ok(None) = child.try_wait() {
                is_dead = false;
            }
        }

        if is_dead {
            *child_guard = None; // Reset
            drop(child_guard); // Release lock to avoid deadlock in spawn
            self.spawn(app)?;
            child_guard = self.child.lock().unwrap();
        }

        let child = child_guard.as_mut().ok_or("Sidecar failed to start")?;

        // 2. Attempt to send request with one retry on failure
        let res = self.write_and_read(child, request);
        
        if res.is_err() {
            // If it failed, maybe the pipe just died/closed unexpectedly
            *child_guard = None;
            drop(child_guard);
            self.spawn(app)?;
            child_guard = self.child.lock().unwrap();
            let child = child_guard.as_mut().ok_or("Sidecar failed to restart")?;
            return self.write_and_read(child, request);
        }

        res
    }

    fn write_and_read(&self, child: &mut Child, request: &str) -> Result<String, String> {
        let stdin = child.stdin.as_mut().ok_or("Failed to open stdin")?;
        stdin.write_all(request.as_bytes()).map_err(|e| e.to_string())?;
        stdin.write_all(b"\n").map_err(|e| e.to_string())?;
        stdin.flush().map_err(|e| e.to_string())?;

        let stdout = child.stdout.as_mut().ok_or("Failed to open stdout")?;
        let mut reader = BufReader::new(stdout);
        let mut line = String::new();
        reader.read_line(&mut line).map_err(|e| e.to_string())?;

        if line.is_empty() {
             return Err("Empty response from sidecar (process likely exited)".into());
        }

        Ok(line)
    }
}

#[cfg(test)]
mod tests {
    use super::generate_api_token;

    #[test]
    fn generates_64_char_unique_hex_tokens() {
        let t1 = generate_api_token().expect("token 1");
        let t2 = generate_api_token().expect("token 2");

        assert_eq!(t1.len(), 64);
        assert_eq!(t2.len(), 64);
        assert!(t1.chars().all(|c| matches!(c, '0'..='9' | 'a'..='f')));
        assert!(t2.chars().all(|c| matches!(c, '0'..='9' | 'a'..='f')));
        assert_ne!(t1, t2);
    }
}
