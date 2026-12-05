//! Extension-only remote door. Core is reached only by fixed public commands.
#[cfg(test)]
extern crate self as tmt_remote;
pub mod admission;
pub mod approval;
pub mod audit;
pub mod authority;
pub mod budgets;
pub mod canonical;
pub mod control;
pub mod core;
pub mod crypto;
pub mod devices;
pub mod diagnostics;
pub mod error;
pub mod http;
pub mod journal;
pub mod limits;
pub mod management;
pub mod members;
pub mod message;
pub mod mount;
pub mod object_service;
pub mod objects;
pub mod open;
pub mod operations;
pub mod pages;
pub mod pairing;
pub mod reads;
pub mod routes;
pub mod session;
pub mod settings;
mod shell;
pub mod site;
pub mod state;
pub mod store;
pub mod transport;
pub mod wire;

#[cfg(test)]
#[allow(dead_code)]
#[path = "../tests/support/core.rs"]
pub(crate) mod core_fixture;

#[cfg(test)]
#[path = "serve/test_isolation.rs"]
pub(crate) mod test_isolation;
