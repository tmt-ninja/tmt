//! Outputs filesystem-only native registry observations for the fixture.
use tmt_adapters::{
    drivers::{Detection, Registry},
    skill_installation::ProviderEnvironment,
};

fn main() -> std::io::Result<()> {
    let environment = ProviderEnvironment::capture()?;
    for (driver, detection) in Registry::builtin().detect(&environment) {
        let (state, reason) = match &detection {
            Detection::Present { version: None } => ("present", ""),
            Detection::ConfigOnly => ("config-only", ""),
            Detection::Broken { reason } => ("broken", reason.as_str()),
            Detection::Absent => ("absent", ""),
            Detection::Present { version: Some(_) } => panic!("registry unexpectedly ran a version probe"),
        };
        println!("{}\t{}\t{}", driver.name(), state, reason);
    }
    Ok(())
}
