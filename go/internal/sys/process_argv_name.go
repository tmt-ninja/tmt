//go:build darwin || linux

package sys

// ProcessCommName reads one process's command name exactly as `ps -o comm=`
// prints it: Linux /proc/<pid>/comm, macOS argv[0] (native process_info.rs
// name, #7366). Another user's process on macOS is ArgsDenied.
func ProcessCommName(pid int) (string, ArgsStatus) {
	return processCommName(pid)
}
