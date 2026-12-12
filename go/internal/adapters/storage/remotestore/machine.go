package remotestore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type Machine struct {
	ID          string
	RoutePrefix string
}

const routeRoot = "/r/"

var lowerBase32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

var (
	errMachine       = errors.New("invalid machine identity")
	errLegacyMachine = errors.New("invalid legacy machine identity")
)

func readMachine(ctx context.Context, tx *sql.Tx) (Machine, error) {
	var machine Machine
	err := tx.QueryRowContext(ctx, "SELECT machine_id, route_prefix FROM machine WHERE singleton = 1").Scan(&machine.ID, &machine.RoutePrefix)
	return machine, err
}

func machineIn(ctx context.Context, tx *sql.Tx) (Machine, error) {
	machine, err := readMachine(ctx, tx)
	if errors.Is(err, sql.ErrNoRows) {
		machine = Machine{ID: newMachineID(), RoutePrefix: newRoutePrefix()}
		_, err = tx.ExecContext(ctx, "INSERT INTO machine VALUES (1, ?1, ?2)", machine.ID, machine.RoutePrefix)
	}
	if err != nil {
		return Machine{}, err
	}
	if !machineIDShape(machine.ID) || !routePrefixShape(machine.RoutePrefix) {
		return Machine{}, errMachine
	}
	return machine, nil
}

func shortenRoutePrefix(ctx context.Context, tx *sql.Tx) error {
	machine, err := readMachine(ctx, tx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	legacy, ok := strings.CutPrefix(machine.RoutePrefix, routeRoot)
	if !machineIDShape(machine.ID) || !ok || len(legacy) != 32 || strings.ContainsFunc(legacy, notLowerHex) {
		return errLegacyMachine
	}
	_, err = tx.ExecContext(ctx, "UPDATE machine SET route_prefix = ?1 WHERE singleton = 1", newRoutePrefix())
	return err
}

func newMachineID() string { return remoteprotocol.NewID() }

func newRoutePrefix() string {
	var b [10]byte
	rand.Read(b[:])
	return routeRoot + lowerBase32.EncodeToString(b[:])
}

func machineIDShape(id string) bool {
	return storedIDShape(id) && id[14] == '4'
}

func storedIDShape(id string) bool {
	if len(id) != 36 || id == "00000000-0000-0000-0000-000000000000" {
		return false
	}
	for index, char := range id {
		switch index {
		case 8, 13, 18, 23:
			if char != '-' {
				return false
			}
		default:
			if notLowerHex(char) {
				return false
			}
		}
	}
	return true
}

func notLowerHex(char rune) bool {
	return (char < '0' || char > '9') && (char < 'a' || char > 'f')
}

func routePrefixShape(prefix string) bool {
	encoded, ok := strings.CutPrefix(prefix, routeRoot)
	if !ok || len(encoded) != 16 {
		return false
	}
	for _, char := range encoded {
		if (char < 'a' || char > 'z') && (char < '2' || char > '7') {
			return false
		}
	}
	return true
}

// ValidRoutePrefix validates the live control descriptor with the stored route grammar.
func ValidRoutePrefix(path string) bool { return routePrefixShape(path) }
