//! Core-owned, audited system-call boundary. No application policy lives here.

#[cfg(any(target_os = "macos", target_os = "linux"))]
mod terminal;
#[cfg(any(target_os = "macos", target_os = "linux"))]
pub use terminal::{peer_uid, set_window_size, spawn_on_terminal};

#[cfg(target_os = "macos")]
use std::mem::{size_of, zeroed};

/// Atomically rename a path without replacing an existing destination. The
/// caller owns source selection and migration policy; no fallback is performed.
#[cfg(target_os = "macos")]
#[allow(unsafe_code)]
pub fn rename_exclusive(from: &std::path::Path, to: &std::path::Path) -> std::io::Result<()> {
    use std::{ffi::CString, os::unix::ffi::OsStrExt};
    let path = |value: &std::path::Path| {
        CString::new(value.as_os_str().as_bytes())
            .map_err(|error| std::io::Error::new(std::io::ErrorKind::InvalidInput, error))
    };
    let from = path(from)?;
    let to = path(to)?;
    // SAFETY: both pointers reference live NUL-terminated C strings for the
    // synchronous call. renamex_np neither mutates nor retains those buffers.
    // RENAME_EXCL refuses any existing destination atomically.
    if unsafe { libc::renamex_np(from.as_ptr(), to.as_ptr(), libc::RENAME_EXCL) } == 0 {
        Ok(())
    } else {
        Err(std::io::Error::last_os_error())
    }
}

/// Atomic no-replace directory rename on Linux, including musl releases.
/// Use the kernel entry rather than a libc-version-dependent wrapper.
#[cfg(target_os = "linux")]
#[allow(unsafe_code)]
pub fn rename_exclusive(from: &std::path::Path, to: &std::path::Path) -> std::io::Result<()> {
    use std::{ffi::CString, os::unix::ffi::OsStrExt};
    let path = |value: &std::path::Path| {
        CString::new(value.as_os_str().as_bytes())
            .map_err(|error| std::io::Error::new(std::io::ErrorKind::InvalidInput, error))
    };
    let from = path(from)?;
    let to = path(to)?;
    // SAFETY: renameat2's five arguments are the two directory descriptors,
    // live NUL-terminated path pointers and the fixed no-replace flag. The
    // synchronous syscall neither mutates nor retains the string buffers.
    // No fallback can replace the destination on an unsupported kernel.
    let result = unsafe {
        libc::syscall(
            libc::SYS_renameat2,
            libc::AT_FDCWD as libc::c_long,
            from.as_ptr(),
            libc::AT_FDCWD as libc::c_long,
            to.as_ptr(),
            libc::RENAME_NOREPLACE as libc::c_long,
        )
    };
    if result == 0 {
        Ok(())
    } else {
        Err(std::io::Error::last_os_error())
    }
}

/// Read one process's BSD information. Invalid, unavailable and short kernel
/// responses are not evidence. Callers own deadlines and fallback policy.
#[cfg(target_os = "macos")]
#[allow(unsafe_code)]
pub fn bsd_info(pid: i32) -> Option<libc::proc_bsdinfo> {
    if pid <= 0 {
        return None;
    }
    let size = i32::try_from(size_of::<libc::proc_bsdinfo>()).ok()?;
    // SAFETY: proc_bsdinfo is a C-layout struct containing only integer fields
    // and integer arrays, for which all-zero bytes are valid. Zero-init also
    // initializes every field the kernel might not write. The buffer
    // has size_of::<proc_bsdinfo>() bytes; finish refuses bytes != that size
    // before the value is exposed as process evidence.
    let mut info: libc::proc_bsdinfo = unsafe { zeroed() };
    // SAFETY: info is a live, aligned, zero-initialized proc_bsdinfo buffer of
    // exactly size_of::<proc_bsdinfo>() bytes. The synchronous call receives
    // that exact size and does not retain its pointer. finish checks bytes ==
    // size_of::<proc_bsdinfo>(); errors and partial writes never escape.
    let bytes = unsafe {
        libc::proc_pidinfo(
            pid,
            libc::PROC_PIDTBSDINFO,
            0,
            std::ptr::from_mut(&mut info).cast(),
            size,
        )
    };
    finish(info, bytes)
}

#[cfg(target_os = "macos")]
fn finish(info: libc::proc_bsdinfo, bytes: i32) -> Option<libc::proc_bsdinfo> {
    (usize::try_from(bytes).ok() == Some(size_of::<libc::proc_bsdinfo>())).then_some(info)
}

/// One process's current directory as an absolute UTF-8 path. A process that
/// is gone or unreadable, a short kernel response, and a path that is not
/// UTF-8 are not evidence: `None`, never a lossy path. Callers own deadlines,
/// incarnation checks and what the path may be used for.
#[cfg(target_os = "macos")]
#[allow(unsafe_code)]
pub fn process_cwd(pid: i32) -> Option<String> {
    if pid <= 0 {
        return None;
    }
    let size = i32::try_from(size_of::<libc::proc_vnodepathinfo>()).ok()?;
    // SAFETY: proc_vnodepathinfo is a C-layout struct of integers and integer
    // arrays, for which all-zero bytes are valid; zero-init also initializes
    // every byte the kernel might not write.
    let mut info: libc::proc_vnodepathinfo = unsafe { zeroed() };
    // SAFETY: info is a live, aligned, zero-initialized buffer of exactly
    // size_of::<proc_vnodepathinfo>() bytes, and the synchronous call receives
    // that exact size and does not retain the pointer. directory checks the
    // reported byte count before any byte is read as a path.
    let bytes = unsafe {
        libc::proc_pidinfo(
            pid,
            libc::PROC_PIDVNODEPATHINFO,
            0,
            std::ptr::from_mut(&mut info).cast(),
            size,
        )
    };
    directory(&info, bytes)
}

#[cfg(target_os = "macos")]
fn directory(info: &libc::proc_vnodepathinfo, bytes: i32) -> Option<String> {
    if usize::try_from(bytes).ok() != Some(size_of::<libc::proc_vnodepathinfo>()) {
        return None;
    }
    let path: Vec<u8> = info
        .pvi_cdir
        .vip_path
        .iter()
        .flatten()
        .map(|byte| *byte as u8)
        .collect();
    let end = path.iter().position(|byte| *byte == 0)?;
    absolute(std::str::from_utf8(&path[..end]).ok()?)
}

/// One process's current directory as an absolute UTF-8 path; see the macOS
/// variant. A directory that was removed reads as `… (deleted)` and is refused.
#[cfg(target_os = "linux")]
pub fn process_cwd(pid: i32) -> Option<String> {
    if pid <= 0 {
        return None;
    }
    let path = std::fs::read_link(format!("/proc/{pid}/cwd")).ok()?;
    let path = path.into_os_string().into_string().ok()?;
    absolute(&path).filter(|path| !path.ends_with(" (deleted)"))
}

/// One process's command name as the kernel keeps it (macOS `pbi_name`, else
/// `pbi_comm`; Linux `/proc/<pid>/comm`), lossily decoded. It is untrusted display
/// text that the process can set itself: callers clean and bound it before showing
/// it. A process that is gone or unreadable has no name.
#[cfg(target_os = "macos")]
pub fn process_name(pid: i32) -> Option<String> {
    let info = bsd_info(pid)?;
    let text = |raw: &[libc::c_char]| {
        let bytes: Vec<u8> = raw
            .iter()
            .map(|byte| *byte as u8)
            .take_while(|byte| *byte != 0)
            .collect();
        (!bytes.is_empty()).then(|| String::from_utf8_lossy(&bytes).into_owned())
    };
    text(&info.pbi_name).or_else(|| text(&info.pbi_comm))
}

/// One process's command name; see the macOS variant.
#[cfg(target_os = "linux")]
pub fn process_name(pid: i32) -> Option<String> {
    if pid <= 0 {
        return None;
    }
    let bytes = std::fs::read(format!("/proc/{pid}/comm")).ok()?;
    let bytes = bytes.strip_suffix(b"\n").unwrap_or(&bytes);
    (!bytes.is_empty()).then(|| String::from_utf8_lossy(bytes).into_owned())
}

/// Why a process's argument vector was not read. Each one fails closed: a caller never
/// completes or replaces the read from another source.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ArgsError {
    /// No such process, or a zombie whose arguments are already gone.
    Gone,
    /// Another user's process: only a privileged reader (such as setuid `ps`) may read it.
    Denied,
    /// The kernel answered something this reader cannot vouch for: truncated, malformed,
    /// over the size cap, or an unexpected error.
    Unreadable,
}

/// The most argument bytes read for one process. Larger vectors are `Unreadable`.
pub const ARGS_LIMIT: usize = 1 << 20;

/// One process's argument vector, `argv[0]` first, lossily decoded (macOS
/// `KERN_PROCARGS2`, Linux `/proc/<pid>/cmdline`). It is what `ps -o args=` joins with
/// spaces, and on macOS `argv[0]` is what `ps -o comm=` prints. The process can rewrite
/// it, so it is untrusted text; callers own incarnation checks around the read.
#[cfg(target_os = "macos")]
#[allow(unsafe_code)]
pub fn process_argv(pid: i32) -> Result<Vec<String>, ArgsError> {
    if pid <= 0 {
        return Err(ArgsError::Gone);
    }
    let mut mib = [libc::CTL_KERN, libc::KERN_PROCARGS2, pid];
    let mut buffer = vec![0u8; ARGS_LIMIT];
    let mut written: libc::size_t = buffer.len();
    // SAFETY: bounds relied on: `mib` is a live array of exactly 3 `c_int`s and the call is
    // told 3; `buffer` is a live, writable allocation of `ARGS_LIMIT` bytes and `written`
    // starts at exactly `buffer.len()`, so the kernel writes at most that many bytes and
    // stores the count back in `written`. The new-value pointer is null with length 0, so
    // nothing is set. The call is synchronous and keeps no pointer. `written` is checked
    // against `buffer.len()` below before any byte is read, and the parser never indexes
    // past `written`.
    let status = unsafe {
        libc::sysctl(
            mib.as_mut_ptr(),
            3,
            buffer.as_mut_ptr().cast(),
            &mut written,
            std::ptr::null_mut(),
            0,
        )
    };
    if status != 0 {
        // macOS answers EINVAL both for a zombie and for another user's process; a signal
        // probe tells another user's live process (EPERM) from one that is gone.
        return Err(match std::io::Error::last_os_error().raw_os_error() {
            Some(libc::ESRCH) => ArgsError::Gone,
            Some(libc::EINVAL | libc::EPERM | libc::EACCES) => {
                // SAFETY: bounds relied on: `pid > 0` was checked on entry, so this never
                // names a process group (0 or negative) or every process (-1). Signal 0
                // sends nothing: kill only checks that `pid` exists and that this process
                // may signal it, takes no pointer and touches no memory. errno is read
                // immediately after, before any other call.
                let probe = unsafe { libc::kill(pid, 0) };
                match (probe, std::io::Error::last_os_error().raw_os_error()) {
                    (0, _) if bsd_info(pid).is_some_and(|info| info.pbi_status == libc::SZOMB) => {
                        ArgsError::Gone
                    }
                    (0, _) => ArgsError::Unreadable,
                    (_, Some(libc::EPERM)) => ArgsError::Denied,
                    (_, Some(libc::ESRCH)) => ArgsError::Gone,
                    _ => ArgsError::Unreadable,
                }
            }
            _ => ArgsError::Unreadable,
        });
    }
    if written > buffer.len() {
        return Err(ArgsError::Unreadable);
    }
    parse_procargs2(&buffer[..written])
}

/// One process's argument vector; see the macOS variant.
#[cfg(target_os = "linux")]
pub fn process_argv(pid: i32) -> Result<Vec<String>, ArgsError> {
    use std::io::Read;
    if pid <= 0 {
        return Err(ArgsError::Gone);
    }
    let file = std::fs::File::open(format!("/proc/{pid}/cmdline")).map_err(|error| match error
        .kind()
    {
        std::io::ErrorKind::NotFound => ArgsError::Gone,
        std::io::ErrorKind::PermissionDenied => ArgsError::Denied,
        _ => ArgsError::Unreadable,
    })?;
    let mut bytes = Vec::new();
    file.take(ARGS_LIMIT as u64 + 1)
        .read_to_end(&mut bytes)
        .map_err(|_| ArgsError::Unreadable)?;
    parse_cmdline(&bytes)
}

/// `/proc/<pid>/cmdline`: NUL-terminated arguments. Empty (a kernel thread or a zombie),
/// over the cap, or with an empty `argv[0]` is unreadable.
#[cfg(any(test, target_os = "linux"))]
fn parse_cmdline(bytes: &[u8]) -> Result<Vec<String>, ArgsError> {
    if bytes.is_empty() || bytes.len() > ARGS_LIMIT {
        return Err(ArgsError::Unreadable);
    }
    let bytes = bytes.strip_suffix(b"\0").unwrap_or(bytes);
    let argv: Vec<String> = bytes
        .split(|byte| *byte == 0)
        .map(|arg| String::from_utf8_lossy(arg).into_owned())
        .collect();
    if argv.first().is_none_or(String::is_empty) {
        return Err(ArgsError::Unreadable);
    }
    Ok(argv)
}

/// The macOS `KERN_PROCARGS2` layout: a native-endian `argc`, the exec path and its NUL,
/// NUL padding, then `argc` NUL-terminated arguments (the environment after them is never
/// read). Anything short of that, or an `argc` outside 1..=4096, is unreadable: a
/// truncated buffer is never a shorter argument vector.
pub fn parse_procargs2(bytes: &[u8]) -> Result<Vec<String>, ArgsError> {
    let count = bytes
        .first_chunk::<4>()
        .map(|raw| i32::from_ne_bytes(*raw))
        .filter(|count| (1..=4096).contains(count))
        .ok_or(ArgsError::Unreadable)?;
    let rest = &bytes[4..];
    let path_end = rest
        .iter()
        .position(|byte| *byte == 0)
        .ok_or(ArgsError::Unreadable)?;
    let mut rest = &rest[path_end..];
    let start = rest
        .iter()
        .position(|byte| *byte != 0)
        .ok_or(ArgsError::Unreadable)?;
    rest = &rest[start..];
    let mut argv = Vec::with_capacity(count as usize);
    for _ in 0..count {
        let end = rest
            .iter()
            .position(|byte| *byte == 0)
            .ok_or(ArgsError::Unreadable)?;
        argv.push(String::from_utf8_lossy(&rest[..end]).into_owned());
        rest = &rest[end + 1..];
    }
    if argv[0].is_empty() {
        return Err(ArgsError::Unreadable);
    }
    Ok(argv)
}

/// One process's kernel record as `ps` reads it for pid, ppid, stat and lstart
/// (`sysctl KERN_PROC_PID` into a `struct kinfo_proc`). Unlike `proc_pidinfo`, the kernel
/// answers it for every user's process, root's and PID 1 included (#7372).
#[cfg(target_os = "macos")]
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct ProcessRecord {
    pub pid: i32,
    pub parent: i32,
    /// `p_stat`: SIDL 1, SRUN 2, SSLEEP 3, SSTOP 4, SZOMB 5.
    pub status: u8,
    pub start_seconds: i64,
    pub start_micros: i32,
}

/// Why there is no [`ProcessRecord`].
#[cfg(target_os = "macos")]
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RecordError {
    /// The kernel answered zero bytes: no such process.
    Gone,
    /// A failed call, a record of any size but `KINFO_PROC_SIZE`, a record naming another
    /// pid, or a platform without the 64-bit layout. It fails closed and is never `Gone`.
    Unreadable,
}

/// The layout of xnu's `struct kinfo_proc` (`bsd/sys/sysctl.h`), which holds
/// `struct extern_proc kp_proc` (`bsd/sys/proc.h`) then `struct eproc kp_eproc`
/// (`bsd/sys/sysctl.h`), for 64-bit macOS (arm64 and x86_64): its size, and the offsets of
/// `kp_proc.p_un.__p_starttime` (a `timeval`: `tv_sec` then `tv_usec`), `kp_proc.p_stat`,
/// `kp_proc.p_pid` and `kp_eproc.e_ppid`. libc defines no `kinfo_proc` for Apple targets;
/// these were checked against `ps` for every process on a host, and a live parity test pins
/// them for this process's chain, a root-owned process and PID 1.
#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
const KINFO_PROC_SIZE: usize = 648;
#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
const START_SECONDS: usize = 0;
#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
const START_MICROS: usize = 8;
#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
const STATUS: usize = 36;
#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
const PID: usize = 40;
#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
const PARENT: usize = 560;
#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
const _: () = assert!(PARENT + 4 <= KINFO_PROC_SIZE && START_MICROS + 4 <= STATUS);

/// See [`ProcessRecord`] and [`RecordError`].
#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
#[allow(unsafe_code)]
pub fn process_record(pid: i32) -> Result<ProcessRecord, RecordError> {
    if pid <= 0 {
        return Err(RecordError::Unreadable);
    }
    let mut mib = [libc::CTL_KERN, libc::KERN_PROC, libc::KERN_PROC_PID, pid];
    let mut buffer = [0u8; KINFO_PROC_SIZE];
    let mut size: libc::size_t = buffer.len();
    // SAFETY: bounds relied on: `mib` is a live array of exactly 4 `c_int`s and the call is
    // told 4. `buffer` is a live, writable array of exactly `KINFO_PROC_SIZE` bytes and
    // `size` starts at exactly `buffer.len()`, so the kernel writes at most that many bytes
    // and stores the count back in `size`. The new-value pointer is null with length 0, so
    // nothing is set. The call is synchronous and keeps no pointer. Below, `size` must equal
    // `KINFO_PROC_SIZE` before any field is read (zero bytes means the process is gone),
    // and every read is a fixed in-bounds slice of `buffer`.
    let status = unsafe {
        libc::sysctl(
            mib.as_mut_ptr(),
            4,
            buffer.as_mut_ptr().cast(),
            &mut size,
            std::ptr::null_mut(),
            0,
        )
    };
    if status != 0 {
        return Err(RecordError::Unreadable);
    }
    record_from(pid, &buffer, size)
}

/// A record's size decides before any field is read: zero bytes is `Gone`, any size but
/// `KINFO_PROC_SIZE` is `Unreadable`.
#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
fn record_from(
    pid: i32,
    buffer: &[u8; KINFO_PROC_SIZE],
    size: usize,
) -> Result<ProcessRecord, RecordError> {
    match size {
        0 => return Err(RecordError::Gone),
        KINFO_PROC_SIZE => {}
        _ => return Err(RecordError::Unreadable),
    }
    let record = parse_kinfo_proc(buffer);
    if record.pid == pid {
        Ok(record)
    } else {
        Err(RecordError::Unreadable)
    }
}

/// Without the 64-bit layout there is no record: links fail closed.
#[cfg(all(target_os = "macos", not(target_pointer_width = "64")))]
pub fn process_record(_pid: i32) -> Result<ProcessRecord, RecordError> {
    Err(RecordError::Unreadable)
}

#[cfg(all(target_os = "macos", target_pointer_width = "64"))]
fn parse_kinfo_proc(bytes: &[u8; KINFO_PROC_SIZE]) -> ProcessRecord {
    let i32_at = |at: usize| i32::from_ne_bytes(bytes[at..at + 4].try_into().expect("4 bytes"));
    ProcessRecord {
        pid: i32_at(PID),
        parent: i32_at(PARENT),
        status: bytes[STATUS],
        start_seconds: i64::from_ne_bytes(
            bytes[START_SECONDS..START_SECONDS + 8]
                .try_into()
                .expect("8 bytes"),
        ),
        start_micros: i32_at(START_MICROS),
    }
}

/// The absolute path of one process's own executable (macOS `proc_pidpath`, Linux
/// `/proc/<pid>/exe`). A process that is gone or unreadable, a path that is not UTF-8 and
/// a replaced executable (`… (deleted)`) are `None`. Callers own incarnation checks.
#[cfg(target_os = "macos")]
#[allow(unsafe_code)]
pub fn process_executable(pid: i32) -> Option<String> {
    if pid <= 0 {
        return None;
    }
    let mut buffer = vec![0u8; libc::PROC_PIDPATHINFO_MAXSIZE as usize];
    let size = u32::try_from(buffer.len()).ok()?;
    // SAFETY: buffer is a live, writable allocation of exactly `size` bytes, and the
    // synchronous call writes at most that many and does not retain the pointer. The
    // returned length is checked against the buffer before any byte is read.
    let written = unsafe { libc::proc_pidpath(pid, buffer.as_mut_ptr().cast(), size) };
    let written = usize::try_from(written)
        .ok()
        .filter(|n| *n > 0 && *n <= buffer.len())?;
    absolute(std::str::from_utf8(&buffer[..written]).ok()?)
}

/// The absolute path of one process's own executable; see the macOS variant.
#[cfg(target_os = "linux")]
pub fn process_executable(pid: i32) -> Option<String> {
    if pid <= 0 {
        return None;
    }
    let path = std::fs::read_link(format!("/proc/{pid}/exe")).ok()?;
    let path = path.into_os_string().into_string().ok()?;
    absolute(&path).filter(|path| !path.ends_with(" (deleted)"))
}

#[cfg(any(target_os = "macos", target_os = "linux"))]
fn absolute(path: &str) -> Option<String> {
    path.starts_with('/').then(|| path.to_owned())
}

#[cfg(all(test, target_os = "macos"))]
mod tests {
    use super::*;

    #[test]
    fn current_process_has_kernel_identity() {
        let pid = std::process::id();
        let info = bsd_info(pid as i32).expect("current process BSD info");
        assert_eq!(info.pbi_pid, pid);
        assert!(info.pbi_start_tvsec > 0);
        assert!(info.pbi_ppid > 0);
    }

    #[test]
    fn invalid_process_is_not_evidence() {
        assert_eq!(
            process_executable(std::process::id() as i32),
            std::env::current_exe()
                .and_then(std::fs::canonicalize)
                .ok()
                .and_then(|path| path.into_os_string().into_string().ok())
        );
        assert!(process_executable(0).is_none());
        assert!(process_executable(i32::MAX).is_none());
        assert!(bsd_info(0).is_none());
        assert!(bsd_info(-1).is_none());
        assert!(bsd_info(i32::MAX).is_none());
    }

    #[test]
    fn partial_oversized_and_failed_responses_are_refused() {
        let size = size_of::<libc::proc_bsdinfo>() as i32;
        for bytes in [-1, 0, size - 1, size + 1] {
            let info = bsd_info(std::process::id() as i32).unwrap();
            assert!(finish(info, bytes).is_none(), "reported byte count {bytes}");
        }
        let info = bsd_info(std::process::id() as i32).unwrap();
        assert!(finish(info, size).is_some());
    }

    fn vnode_path(text: &[u8]) -> libc::proc_vnodepathinfo {
        // SAFETY (test): an all-integer C struct, valid when zeroed.
        #[allow(unsafe_code)]
        let mut info: libc::proc_vnodepathinfo = unsafe { zeroed() };
        for (index, byte) in text.iter().enumerate() {
            info.pvi_cdir.vip_path[index / 32][index % 32] = *byte as libc::c_char;
        }
        info
    }

    #[test]
    fn a_directory_needs_the_exact_size_a_terminator_and_utf8() {
        let size = size_of::<libc::proc_vnodepathinfo>() as i32;
        let info = vnode_path(b"/work/project");
        assert_eq!(directory(&info, size).as_deref(), Some("/work/project"));
        for bytes in [-1, 0, size - 1, size + 1] {
            assert!(
                directory(&info, bytes).is_none(),
                "reported byte count {bytes}"
            );
        }
        assert!(
            directory(&vnode_path(b"/work/\xff"), size).is_none(),
            "not UTF-8"
        );
        assert!(directory(&vnode_path(b"relative"), size).is_none());
        assert!(
            directory(&vnode_path(&[b'/'; 1024]), size).is_none(),
            "no terminator"
        );
    }
}

#[cfg(all(test, any(target_os = "macos", target_os = "linux")))]
mod rename_tests {
    use super::rename_exclusive;
    use std::{
        fs,
        sync::atomic::{AtomicU64, Ordering},
    };
    #[test]
    fn exclusive_rename_moves_bytes_and_never_replaces_a_destination() {
        static NEXT: AtomicU64 = AtomicU64::new(0);
        let root = std::env::temp_dir().join(format!(
            "tmt-sys-rename-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        fs::create_dir(&root).unwrap();
        let from = root.join("from");
        let to = root.join("to");
        fs::create_dir(&from).unwrap();
        fs::write(from.join("bytes"), b"source").unwrap();
        fs::create_dir(&to).unwrap();
        fs::write(to.join("bytes"), b"destination").unwrap();
        let error = rename_exclusive(&from, &to).unwrap_err();
        assert_eq!(error.kind(), std::io::ErrorKind::AlreadyExists);
        assert_eq!(fs::read(to.join("bytes")).unwrap(), b"destination");
        assert_eq!(fs::read(from.join("bytes")).unwrap(), b"source");
        fs::remove_dir_all(&to).unwrap();
        rename_exclusive(&from, &to).unwrap();
        assert!(!from.exists());
        assert_eq!(fs::read(to.join("bytes")).unwrap(), b"source");
        fs::remove_dir_all(root).unwrap();
    }
}

#[cfg(all(test, any(target_os = "macos", target_os = "linux")))]
mod cwd_tests {
    use super::process_cwd;

    #[test]
    fn the_current_directory_of_this_process_and_none_for_no_process() {
        let here = std::env::current_dir().unwrap().canonicalize().unwrap();
        let read = process_cwd(std::process::id() as i32).expect("own directory");
        assert_eq!(std::path::Path::new(&read).canonicalize().unwrap(), here);
        for pid in [0, -1, i32::MAX] {
            assert!(process_cwd(pid).is_none(), "{pid}");
        }
    }

    #[test]
    fn a_child_reports_its_own_directory_and_nothing_once_reaped() {
        let directory = std::env::temp_dir().canonicalize().unwrap();
        let mut child = std::process::Command::new("/bin/sh")
            .args(["-c", "read line"])
            .current_dir(&directory)
            .stdin(std::process::Stdio::piped())
            .spawn()
            .unwrap();
        let pid = child.id() as i32;
        let read = process_cwd(pid).expect("child directory");
        assert_eq!(
            std::path::Path::new(&read).canonicalize().unwrap(),
            directory
        );
        drop(child.stdin.take());
        child.wait().unwrap();
        assert!(process_cwd(pid).is_none(), "reaped");
    }
}

#[cfg(all(test, any(target_os = "macos", target_os = "linux")))]
mod name_tests {
    use super::process_name;

    #[test]
    fn a_child_is_named_by_its_program_and_nothing_once_reaped() {
        let mut child = std::process::Command::new("sleep")
            .arg("30")
            .spawn()
            .unwrap();
        let pid = child.id() as i32;
        assert_eq!(process_name(pid).as_deref(), Some("sleep"));
        child.kill().unwrap();
        child.wait().unwrap();
        assert!(process_name(pid).is_none(), "reaped");
        for pid in [0, -1, i32::MAX] {
            assert!(process_name(pid).is_none(), "{pid}");
        }
    }
}

#[cfg(test)]
mod argv_layout_tests {
    use super::{ArgsError, parse_cmdline, parse_procargs2};

    fn procargs(count: i32, body: &[u8]) -> Vec<u8> {
        let mut bytes = count.to_ne_bytes().to_vec();
        bytes.extend_from_slice(body);
        bytes
    }

    #[test]
    fn procargs2_reads_exactly_argc_arguments_after_the_padded_exec_path() {
        let bytes = procargs(2, b"/bin/sleep\0\0\0\0renamed\x0030\0HOME=/x\0");
        assert_eq!(parse_procargs2(&bytes).unwrap(), ["renamed", "30"]);
    }

    #[test]
    fn a_malformed_or_truncated_procargs2_buffer_is_unreadable() {
        for bytes in [
            vec![],
            vec![1, 0],
            procargs(0, b"/bin/sleep\0\0sleep\0"),
            procargs(-1, b"/bin/sleep\0\0sleep\0"),
            procargs(5000, b"/bin/sleep\0\0sleep\0"),
            procargs(1, b"/bin/sleep"),
            procargs(1, b"/bin/sleep\0\0\0\0"),
            procargs(2, b"/bin/sleep\0\0sleep\0"),
            procargs(1, b"/bin/sleep\0\0sleep"),
            procargs(1, b"/bin/sleep\0\0\0"),
        ] {
            assert_eq!(
                parse_procargs2(&bytes),
                Err(ArgsError::Unreadable),
                "{bytes:?}"
            );
        }
    }

    #[test]
    fn cmdline_splits_on_nul_and_refuses_empty_or_oversized_vectors() {
        assert_eq!(
            parse_cmdline(b"codex\0exec\0a b\0").unwrap(),
            ["codex", "exec", "a b"]
        );
        assert_eq!(parse_cmdline(b"retitled proc").unwrap(), ["retitled proc"]);
        for bytes in [&b""[..], b"\0", b"\0arg\0"] {
            assert_eq!(
                parse_cmdline(bytes),
                Err(ArgsError::Unreadable),
                "{bytes:?}"
            );
        }
        assert_eq!(
            parse_cmdline(&vec![b'a'; super::ARGS_LIMIT + 1]),
            Err(ArgsError::Unreadable)
        );
    }
}

#[cfg(all(test, any(target_os = "macos", target_os = "linux")))]
mod argv_tests {
    use super::{ArgsError, process_argv};

    fn ps(field: &str, pid: u32) -> String {
        let output = std::process::Command::new("ps")
            .args(["-ww", "-o", field, "-p", &pid.to_string()])
            .env("LC_ALL", "C")
            .output()
            .unwrap();
        String::from_utf8(output.stdout).unwrap().trim().to_owned()
    }

    /// Exact parity with what `ps` prints for the same live processes: `args=` is the vector
    /// joined with spaces, and on macOS `comm=` is `argv[0]`, here deliberately not the
    /// executable's path.
    #[test]
    fn argv_matches_ps_on_a_live_chain_including_a_renamed_argv0() {
        let mut child = std::process::Command::new("python3")
            .args([
                "-c",
                "import os, sys; os.execv('/bin/sleep', ['renamed-zero', '30'])",
            ])
            .spawn()
            .unwrap();
        let renamed = child.id();
        let started = std::time::Instant::now();
        while process_argv(renamed as i32)
            .ok()
            .and_then(|argv| argv.first().cloned())
            != Some("renamed-zero".to_owned())
        {
            assert!(
                started.elapsed() < std::time::Duration::from_secs(10),
                "exec"
            );
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
        for pid in [
            renamed,
            std::process::id(),
            std::os::unix::process::parent_id(),
        ] {
            let argv = process_argv(pid as i32).unwrap();
            assert_eq!(argv.join(" "), ps("args=", pid), "{pid}");
            #[cfg(target_os = "macos")]
            assert_eq!(argv[0], ps("comm=", pid), "{pid}");
        }
        child.kill().unwrap();
        child.wait().unwrap();
        assert_eq!(process_argv(renamed as i32), Err(ArgsError::Gone), "reaped");
        for pid in [0, -1] {
            assert_eq!(process_argv(pid), Err(ArgsError::Gone), "{pid}");
        }
    }

    /// Another user's process is denied on macOS, where only setuid `ps` may read it; it is
    /// never read some other way.
    #[cfg(target_os = "macos")]
    #[test]
    fn another_users_process_is_denied_not_read() {
        if current_uid() == 0 {
            return;
        }
        assert_eq!(process_argv(1), Err(ArgsError::Denied));
    }

    #[cfg(target_os = "macos")]
    fn current_uid() -> u32 {
        let output = std::process::Command::new("id").arg("-u").output().unwrap();
        String::from_utf8(output.stdout)
            .unwrap()
            .trim()
            .parse()
            .unwrap()
    }
}

#[cfg(all(test, target_os = "macos", target_pointer_width = "64"))]
mod record_tests {
    use super::{KINFO_PROC_SIZE, RecordError, process_record, record_from};

    fn ps(pid: i32) -> (i32, i64) {
        let output = std::process::Command::new("ps")
            .args(["-o", "ppid=,lstart=", "-p", &pid.to_string()])
            .env("LC_ALL", "C")
            .env("TZ", "UTC")
            .output()
            .unwrap();
        let text = String::from_utf8(output.stdout).unwrap();
        let (parent, start) = text.trim().split_once(char::is_whitespace).unwrap();
        let date = std::process::Command::new("date")
            .args(["-j", "-u", "-f", "%a %b %e %T %Y", start.trim(), "+%s"])
            .env("LC_ALL", "C")
            .output()
            .unwrap();
        (
            parent.parse().unwrap(),
            String::from_utf8(date.stdout)
                .unwrap()
                .trim()
                .parse()
                .unwrap(),
        )
    }

    /// Parity with `ps` for this chain, a root-owned process and PID 1: the kernel record
    /// is readable for all of them without privilege, unlike `proc_pidinfo` (#7372).
    #[test]
    fn the_kernel_record_matches_ps_for_the_chain_a_root_process_and_pid_one() {
        let root = String::from_utf8(
            std::process::Command::new("ps")
                .args(["-A", "-o", "pid=,uid="])
                .output()
                .unwrap()
                .stdout,
        )
        .unwrap()
        .lines()
        .filter_map(|line| {
            let mut fields = line.split_whitespace();
            Some((fields.next()?.parse::<i32>().ok()?, fields.next()?))
        })
        .find(|(pid, uid)| *pid > 1 && *uid == "0")
        .map(|(pid, _)| pid)
        .expect("a root process");
        let mut pids = vec![1, root];
        let mut pid = std::process::id() as i32;
        while pid > 1 {
            pids.push(pid);
            pid = process_record(pid).expect("chain record").parent;
        }
        for pid in pids {
            let record = process_record(pid).unwrap_or_else(|error| panic!("{pid}: {error:?}"));
            let (parent, start) = ps(pid);
            assert_eq!(record.pid, pid);
            assert_eq!(record.parent, parent, "{pid}");
            assert_eq!(record.start_seconds, start, "{pid}");
            assert!((0..1_000_000).contains(&record.start_micros), "{pid}");
            assert!((1..=5).contains(&record.status), "{pid}");
        }
    }

    #[test]
    fn a_reaped_pid_is_gone_and_an_invalid_one_unreadable() {
        let mut child = std::process::Command::new("sleep")
            .arg("30")
            .spawn()
            .unwrap();
        let pid = child.id() as i32;
        assert!(process_record(pid).is_ok());
        child.kill().unwrap();
        child.wait().unwrap();
        assert_eq!(process_record(pid), Err(RecordError::Gone), "reaped");
        for pid in [0, -1] {
            assert_eq!(process_record(pid), Err(RecordError::Unreadable), "{pid}");
        }
    }

    /// A record of any size but the layout's fails closed as unreadable, never gone, and
    /// one naming another pid is unreadable too.
    #[test]
    fn a_record_of_another_size_or_pid_is_unreadable_not_gone() {
        let buffer = [0u8; KINFO_PROC_SIZE];
        assert_eq!(record_from(7, &buffer, 0), Err(RecordError::Gone));
        for size in [1, 600, KINFO_PROC_SIZE - 1, KINFO_PROC_SIZE + 1] {
            assert_eq!(
                record_from(7, &buffer, size),
                Err(RecordError::Unreadable),
                "{size}"
            );
        }
        assert_eq!(
            record_from(7, &buffer, KINFO_PROC_SIZE),
            Err(RecordError::Unreadable)
        );
    }
}
