use std::{env, path::PathBuf};
use tmt_adapters::{runtime::RuntimeRegistry, skill_installation::ProviderEnvironment};
use tmt_core::binding::session::{HarnessId, ProviderSessionId, RememberedSession, RuntimeMode};

fn main() {
    let session = RememberedSession {
        harness: HarnessId::new("agy").unwrap(),
        mode: RuntimeMode::new("default").unwrap(),
        provider_session: ProviderSessionId::new(&env::args().nth(1).unwrap()).unwrap(),
        state: None,
        stale_at_ms: None,
        resume_pending_at_ms: None,
    };
    let home = env::var_os("HOME").unwrap();
    let cwd = env::current_dir().unwrap();
    let vars = env::args_os()
        .nth(2)
        .map(|value| ("ANTIGRAVITY_APP_DATA_DIR", PathBuf::from(value)));
    let environment = ProviderEnvironment::from_parts(home, cwd, vec![], vars);
    println!(
        "{:?}",
        RuntimeRegistry::first_party().session_presence(&session, &environment)
    );
}
