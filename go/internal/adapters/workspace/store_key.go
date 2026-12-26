package workspace

import (
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
)

// ServerAddress names one server in this package: the socket of a tmux server,
// and host:socket for a host with a driver. A socket is an absolute path, so
// the two never meet.
func ServerAddress(host, socket string) string {
	if host == "" || host == "tmux" {
		return socket
	}
	return host + ":" + socket
}

func (s SnapshotServer) address() string { return ServerAddress(s.Host, s.Socket) }

func splitAddress(address string) (host, socket string) {
	if host, socket, found := strings.Cut(address, ":"); found && !strings.HasPrefix(address, "/") {
		return host, socket
	}
	return "tmux", address
}

// storeKey is the folder of one server. An older release skips the folder of a
// host with a driver, whose name is not a digest alone.
func storeKey(address string) string {
	host, socket := splitAddress(address)
	if host == "tmux" {
		return digestHex([]byte(socket))
	}
	return host + "-" + digestHex([]byte(socket))
}

func validStoreKey(key string) bool {
	return key == builtinStoreKey || validGenerationID("g:"+key) || driverStoreKey(key)
}

func driverStoreKey(key string) bool {
	index := strings.LastIndexByte(key, '-')
	return index > 0 && hostgrammar.ValidName(key[:index]) && validGenerationID("g:"+key[index+1:])
}

// RecordedServer is a server with a saved workspace.
type RecordedServer struct{ Host, Socket string }

// AcquireSource is Acquire for any host with a server; no host is tmux.
func AcquireSource(root home.Root, host, socket, selector, expect string) (Source, error) {
	if host == "" {
		host = "tmux"
	}
	document, err := Acquire(root, ServerAddress(host, socket), selector, expect)
	return Source{Host: host, Socket: socket, Document: document}, err
}

// AllServers lists every saved server, those of tmux first.
func AllServers(root home.Root) (servers []RecordedServer) {
	for _, socket := range RecordedSockets(root) {
		servers = append(servers, RecordedServer{"tmux", socket})
	}
	return append(servers, RecordedServers(root)...)
}

// SavedServer is the server whose workspaces are saved under this socket. One
// that saved nothing yet counts as tmux, the only host without a driver.
func SavedServer(root home.Root, socket string) RecordedServer {
	for _, server := range RecordedServers(root) {
		if server.Socket == socket {
			return server
		}
	}
	return RecordedServer{Host: "tmux", Socket: socket}
}

// Address names the store of a server.
func (s RecordedServer) Address() string { return ServerAddress(s.Host, s.Socket) }

// RecordedServers lists the servers of hosts with a driver, as RecordedSockets does for tmux.
func RecordedServers(root home.Root) (servers []RecordedServer) {
	directory, err := openWorkspaceDirectory(root)
	if err != nil {
		return nil
	}
	defer directory.Close()
	entries, err := directory.ReadDir(256)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	for _, entry := range entries {
		if !driverStoreKey(entry.Name()) {
			continue
		}
		if address := recordedSocket(directory, entry.Name()); address != "" {
			host, socket := splitAddress(address)
			servers = append(servers, RecordedServer{host, socket})
		}
	}
	slices.SortFunc(servers, func(a, b RecordedServer) int {
		return strings.Compare(ServerAddress(a.Host, a.Socket), ServerAddress(b.Host, b.Socket))
	})
	return servers
}
