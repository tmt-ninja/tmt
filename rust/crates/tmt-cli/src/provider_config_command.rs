//! Local inspection of the same provider defaults used by `tmt run`.

use crate::output::Failure;
use std::io::{self, Write};
use tmt_adapters::{
    config::ConfigPaths,
    runtime::provider_config::{ProviderConfig, ProviderConfigError, ProviderDefaults},
};

pub struct Report {
    providers: Vec<ProviderDefaults>,
}

pub fn failure(error: ProviderConfigError) -> Failure {
    Failure::new("PROVIDER_CONFIG_INVALID", error.to_string(), 1)
}

pub fn show() -> Result<Report, Failure> {
    let paths = ConfigPaths::discover_read_only()?;
    let config = ProviderConfig::read(&paths.global_dir).map_err(failure)?;
    Ok(Report {
        providers: config.show(),
    })
}

impl tmt_cli_style::Render for Report {
    fn human(
        &self,
        output: &mut dyn Write,
        _: &mut dyn Write,
        _: tmt_cli_style::Terminal,
        _: tmt_cli_style::Terminal,
    ) -> io::Result<()> {
        for provider in &self.providers {
            writeln!(output, "{}", provider.provider)?;
            writeln!(
                output,
                "  command [{}] {}",
                provider.command.source.as_str(),
                serde_json::to_string(&provider.command.value)?
            )?;
            for (key, value) in &provider.env {
                writeln!(
                    output,
                    "  env.{key} [{}] {}",
                    value.source.as_str(),
                    serde_json::to_string(&value.value)?
                )?;
            }
        }
        Ok(())
    }

    fn json(&self, output: &mut dyn Write) -> io::Result<()> {
        writeln!(
            output,
            "{}",
            serde_json::json!({ "providers": self.providers })
        )
    }
}
