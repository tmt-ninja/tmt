package remotestore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// MachineKey never hands its seed to session or pairing code.
type MachineKey struct{ key ed25519.PrivateKey }

func (k MachineKey) Public() [32]byte             { return [32]byte(k.key.Public().(ed25519.PublicKey)) }
func (k MachineKey) Sign(message []byte) [64]byte { return [64]byte(ed25519.Sign(k.key, message)) }

func machineKey(dir *os.File) (MachineKey, error) {
	var empty MachineKey
	lock, err := openPrivateFile(dir, "key.lock", os.O_RDWR|os.O_CREATE)
	if err != nil {
		return empty, err
	}
	defer lock.Close()
	held, err := sys.TryLockExclusive(lock)
	if err != nil {
		return empty, err
	}
	if !held {
		return empty, remoteprotocol.NewError("REMOTE_KEY_BUSY", "Machine key publication is already in progress.")
	}
	file, err := openPrivateFile(dir, "machine.key", os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		if err := publishSeed(dir); err != nil {
			return empty, err
		}
		file, err = openPrivateFile(dir, "machine.key", os.O_RDONLY)
	}
	if err != nil {
		return empty, err
	}
	defer file.Close()
	var seed [ed25519.SeedSize + 1]byte
	defer clear(seed[:])
	n, err := io.ReadFull(file, seed[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return empty, err
	}
	if n != ed25519.SeedSize {
		return empty, remoteprotocol.NewError("REMOTE_KEY_INVALID", "Invalid machine key length; the key was not replaced.")
	}
	return MachineKey{ed25519.NewKeyFromSeed(seed[:n])}, nil
}

// Publish by linking the fully synced inode. Never replace an existing key.
func publishSeed(dir *os.File) error {
	var nonce [16]byte
	rand.Read(nonce[:])
	name := ".machine-" + hex.EncodeToString(nonce[:])
	file, err := openPrivateFile(dir, name, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	var seed [ed25519.SeedSize]byte
	rand.Read(seed[:])
	_, err = file.Write(seed[:])
	clear(seed[:])
	err = errors.Join(err, file.Sync(), file.Close())
	if err == nil {
		err = sys.LinkEntry(dir, name, dir, "machine.key")
	}
	return errors.Join(err, sys.UnlinkEntry(dir, name, false), dir.Sync())
}

// DoorError translates local lease and private-file refusals at the CLI boundary.
func DoorError(err error) error {
	switch {
	case errors.Is(err, errAlreadyRun):
		return remoteprotocol.NewError("REMOTE_ALREADY_SERVING", errAlreadyRun.Error())
	case errors.Is(err, errDirectory):
		return remoteprotocol.NewError("REMOTE_STATE_UNSAFE", errDirectory.Error())
	case errors.Is(err, errFile):
		return remoteprotocol.NewError("REMOTE_STATE_UNSAFE", errFile.Error())
	default:
		return err
	}
}

// WithDoor keeps the diagnostic file, key and database inside the exclusive
// lease. Failure publication precedes lease release, even on key refusal.
func WithDoor(ctx context.Context, root string, report func(*os.File) (func(error), error), run func(*Store, MachineKey, *os.File) error) (result error) {
	defer func() { result = DoorError(result) }()
	dir, path, err := openRemoteDirectory(root, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	lease, err := takeServeLease(dir, true)
	if err != nil {
		return err
	}
	defer lease.Close()
	if report != nil {
		f, err := openPrivateFile(dir, "serve-error.json", os.O_RDWR|os.O_CREATE)
		if err != nil {
			return err
		}
		defer f.Close()
		record, err := report(f)
		if err != nil {
			return err
		}
		defer func() {
			if result != nil {
				record(DoorError(result))
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := machineKey(dir)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	db, err := openServingDatabase(ctx, dir, path)
	if err != nil {
		return err
	}
	store := &Store{db: db, serving: &serving{lease: lease, directory: path}}
	defer func() {
		store.mu.Lock()
		defer store.mu.Unlock()
		result = errors.Join(result, store.closeDatabase())
		store.lease = nil
	}()
	return run(store, key, lease)
}

// ConfirmStop never signals a PID. A successor socket under the lease
// prevents a positive acknowledgment about the previous owner.
func ConfirmStop(ctx context.Context, root string) error {
	dir, path, err := openRemoteDirectory(root, false)
	if err != nil {
		return DoorError(err)
	}
	if dir == nil {
		return nil
	}
	defer dir.Close()
	for {
		lease, err := takeServeLease(dir, false)
		if errors.Is(err, errAlreadyRun) {
			select {
			case <-ctx.Done():
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return remoteprotocol.NewError("REMOTE_STOP_TIMEOUT", "Shutdown was requested, but Remote did not release its lifecycle lease within the stop deadline.")
				}
				return remoteprotocol.NewError("REMOTE_STOP_UNCONFIRMED", "Shutdown was requested, but release of the serve lock was not confirmed.")
			case <-time.After(25 * time.Millisecond):
				continue
			}
		}
		if err != nil {
			return DoorError(err)
		}
		defer lease.Close()
		_, err = os.Lstat(filepath.Join(path, "control.sock"))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return remoteprotocol.NewError("REMOTE_STOP_UNCONFIRMED", "Shutdown was requested, but the control socket remains; a new serve may have started.")
	}
}

// ReplacementPort checks the live owner's persisted endpoint without acquiring
// its lease, generating a key, migrating state or modifying the serving store.
func ReplacementPort(ctx context.Context, root, origin, path string) (uint16, error) {
	dir, directory, err := openRemoteDirectory(root, false)
	if err != nil {
		return 0, err
	}
	if dir == nil {
		return 0, errMachine
	}
	defer dir.Close()
	file, err := openPrivateFile(dir, storeLeaf, os.O_RDONLY)
	if err != nil {
		return 0, err
	}
	if err := file.Close(); err != nil {
		return 0, err
	}
	key, err := openPrivateFile(dir, "machine.key", os.O_RDONLY)
	if err != nil {
		return 0, err
	}
	defer key.Close()
	info, err := key.Stat()
	if err != nil || info.Size() != ed25519.SeedSize {
		return 0, errMachine
	}
	db, err := openRemoteSQLite(ctx, directory, storeLeaf, true)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	count, err := migrationCount(ctx, db)
	if err != nil {
		return 0, err
	}
	if count < 6 {
		return 0, errLegacyMachine
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	machine, err := readMachine(ctx, tx)
	if err != nil {
		return 0, err
	}
	if !machineIDShape(machine.ID) || machine.RoutePrefix != path {
		return 0, errMachine
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	port, ok, err := rememberedPort(ctx, db)
	if err != nil {
		return 0, err
	}
	if !ok || origin != "http://127.0.0.1:"+strconv.Itoa(int(port)) {
		return 0, errPort
	}
	return port, nil
}
