package install

import "github.com/tmt-ninja/tmt/go/internal/invoke"

// processHome is the home every default below it starts from: Rust's
// std::env::home_dir, as native reads it at each site this package ports
// (HOME when set and not empty, otherwise the account's entry). It is a
// variable only so that a test under the guard, which may not read the
// account's entry, can stand in for it.
var processHome = invoke.HomeDir
