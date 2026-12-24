fn main() {
  println!("cargo:rerun-if-changed=capabilities");

  let capabilities_pattern = if cfg!(feature = "mcp-bridge")
    && std::env::var("PROFILE").as_deref() == Ok("debug")
  {
    "./capabilities/**/*.json"
  } else {
    "./capabilities/*.json"
  };

  tauri_build::try_build(
    tauri_build::Attributes::new().capabilities_path_pattern(capabilities_pattern),
  )
  .expect("failed to run tauri-build");
}
