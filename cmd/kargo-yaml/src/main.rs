//! kargo-yaml reads YAML for the Kargo controller in a process of its own.
//!
//! The YAML it reads comes from places that a Kargo Project's users control,
//! such as Helm chart repositories and Git repositories, while the controller
//! that reads it serves every Project. Decoding it in the controller with
//! yaml.v3 builds a tree of the whole document, at around 100 times its size.
//! The subcommands here read YAML as a stream of parser events instead, with
//! memory bounded by what they keep rather than by what they are sent, and
//! should that ever fail, run out of memory in a process that asks the kernel
//! to kill it first.
//!
//!     kargo-yaml chart-versions <chart> < index.yaml
//!     kargo-yaml update <updates-json> < in.yaml > out.yaml
//!
//! On failure, a subcommand writes a message to stderr and exits with status
//! 1. A usage error exits with status 2.

mod chart_versions;
mod update;

use std::process::ExitCode;

const USAGE: &str = "usage: kargo-yaml chart-versions <chart> < index.yaml
       kargo-yaml update <updates-json> < in.yaml > out.yaml";

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let result = match args.iter().map(String::as_str).collect::<Vec<_>>()[..] {
        ["chart-versions", chart] => {
            prefer_as_oom_victim();
            chart_versions::run(chart)
        }
        ["update", updates] => {
            prefer_as_oom_victim();
            update::run(updates)
        }
        _ => {
            eprintln!("{USAGE}");
            return ExitCode::from(2);
        }
    };
    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            eprintln!("{e}");
            ExitCode::FAILURE
        }
    }
}

/// Asks the kernel to kill this process, rather than the controller that
/// started it, if the container they share runs out of memory. Raising one's
/// own oom_score_adj needs no privileges. It is best effort, and only exists
/// on Linux.
fn prefer_as_oom_victim() {
    #[cfg(target_os = "linux")]
    let _ = std::fs::write("/proc/self/oom_score_adj", "1000");
}
