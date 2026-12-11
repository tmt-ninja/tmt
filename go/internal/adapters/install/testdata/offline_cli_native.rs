//! Reports native offline admission and stops before inspecting the prefix.
use std::{io, path::Path};
use tmt_adapters::native_install::{InstallRequest, install};
use tmt_core::native_install::{Channel, PinAction};

fn main() {
    let args: Vec<String> = std::env::args().collect();
    assert_eq!(args.len(), 5);
    let [archive, manifest, prefix, target] = &args[1..] else {
        unreachable!()
    };
    let mut checkpoints = 0;
    let result = install(
        InstallRequest {
            archive: Path::new(archive),
            manifest: Path::new(manifest),
            prefix: Path::new(prefix),
            target,
            channel: Channel::Alpha,
            pin: PinAction::Preserve,
        },
        || {
            checkpoints += 1;
            match checkpoints {
                1 => Ok(()),
                2 => Err(io::Error::other("offline admission complete")),
                _ => unreachable!("native install ignored the stop checkpoint"),
            }
        },
    );
    assert!(!Path::new(prefix).exists());
    let error = result.expect_err("native peer entered activation");
    if checkpoints == 2 {
        assert_eq!(error.to_string(), "offline admission complete");
        println!("admitted");
    } else {
        println!("refused: {error}");
    }
}
