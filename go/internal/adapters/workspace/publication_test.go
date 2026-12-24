package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkspacePublicationPreservesProtectedGenerationAcrossRepeatedShrink(t *testing.T) {
	root, socket, store := namedFixture(t)
	// Its members can be started, so they are owed.
	startable := func(at, count int) Snapshot {
		t.Helper()
		snapshot, err := DecodeSnapshot(snapshotFixture(t, socket, at, count))
		if err != nil {
			t.Fatal(err)
		}
		for i := range snapshot.Panes {
			snapshot.Panes[i].Command = nil
		}
		return snapshot
	}
	legacy, err := EncodeSnapshot(startable(100, 4))
	if err != nil {
		t.Fatal(err)
	}
	legacy = append(legacy, '\n')
	latest := filepath.Join(store, "latest.json")
	if err := os.WriteFile(latest, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	generationFile := func(id string) string { return filepath.Join(store, "auto-"+id[2:]+".json") }
	original := "g:" + digestHex(legacy)
	publish := func(at, count int) Snapshot {
		t.Helper()
		snapshot := startable(at, count)
		// A name difference is real topology, including when wall time regresses.
		snapshot.Windows[0].Name += string(rune('a' + at%26))
		published, err := PublishRecorded(root, snapshot)
		if err != nil || !published {
			t.Fatalf("capture %d: published %t, %v", at, published, err)
		}
		return snapshot
	}
	first := publish(99, 1)
	firstBytes, err := EncodeSnapshot(first)
	if err != nil {
		t.Fatal(err)
	}
	for at := 98; at >= 90; at-- {
		publish(at, 1)
	}
	catalogue, err := ReadCatalogue(root, socket)
	if err != nil || len(catalogue.Entries) != 6 || catalogue.Protected == nil || *catalogue.Protected != original {
		t.Fatalf("protected history = %+v, %v", catalogue, err)
	}
	if got := catalogue.Entries[1]; got.CapturedAtMs != 94 || !got.Shrink {
		t.Fatalf("retained ordering = %+v", catalogue.Entries)
	}
	if _, err := os.Lstat(generationFile("g:" + digestHex(firstBytes))); !os.IsNotExist(err) {
		t.Fatalf("evicted generation kept: %v", err)
	}
	if frozen, err := os.ReadFile(generationFile(original)); err != nil || !bytes.Equal(frozen, legacy) {
		t.Fatalf("legacy protected bytes changed: %v", err)
	}
	recovered := publish(89, 4)
	catalogue, err = ReadCatalogue(root, socket)
	if err != nil || len(catalogue.Entries) != 5 ||
		catalogue.Protected == nil || *catalogue.Protected != catalogue.Entries[4].ID || catalogue.Entries[4].Shrink {
		t.Fatalf("recovered history = %+v, %v", catalogue, err)
	}
	recovered.CapturedAtMs--
	if published, err := PublishRecorded(root, recovered); published || err != nil {
		t.Fatalf("same topology churned publication: %t, %v", published, err)
	}
	if _, err := os.Lstat(generationFile(original)); !os.IsNotExist(err) {
		t.Fatalf("superseded protected generation kept: %v", err)
	}
}

func TestWorkspacePublicationRefusesCorruptProjectionAndKeepsForeignFiles(t *testing.T) {
	root, socket, store := namedFixture(t)
	snapshot, err := DecodeSnapshot(snapshotFixture(t, socket, 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	if published, err := PublishRecorded(root, snapshot); !published || err != nil {
		t.Fatalf("first capture: %t, %v", published, err)
	}
	indexPath, latest := filepath.Join(store, "generations.json"), filepath.Join(store, "latest.json")
	index, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(latest, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot.Windows[0].Name = "new"
	if published, err := PublishRecorded(root, snapshot); published || err == nil {
		t.Fatalf("overwrote malformed legacy projection: %t, %v", published, err)
	}
	if got, err := os.ReadFile(indexPath); err != nil || !bytes.Equal(got, index) {
		t.Fatalf("failed publication changed index: %v", err)
	}
	if err := os.Remove(latest); err != nil {
		t.Fatal(err)
	}
	unowned := []byte("different bytes")
	content := []byte("original bytes")
	unownedPath := filepath.Join(store, "auto-"+digestHex(content)+".json")
	if err := os.WriteFile(unownedPath, unowned, 0600); err != nil {
		t.Fatal(err)
	}
	if published, err := PublishRecorded(root, snapshot); !published || err != nil {
		t.Fatalf("missing derived projection blocked commit: %t, %v", published, err)
	}
	if got, err := os.ReadFile(unownedPath); err != nil || !bytes.Equal(got, unowned) {
		t.Fatalf("pruning deleted foreign file: %v", err)
	}
	missingRoot, missingSocket, _ := namedFixture(t)
	snapshot.Server.Socket = missingSocket + "-absent"
	if published, err := PublishRecorded(missingRoot, snapshot); published || !os.IsNotExist(err) {
		t.Fatalf("recorded publication created absent socket store: %t, %v ", published, err)
	}
}

func TestWorkspaceRestoreAcceptanceRespectsConcurrentGenerationChoice(t *testing.T) {
	root, socket, _ := namedFixture(t)
	publish := func(at, panes int) {
		t.Helper()
		snapshot, err := DecodeSnapshot(snapshotFixture(t, socket, at, panes))
		if err != nil {
			t.Fatal(err)
		}
		if published, err := PublishRecorded(root, snapshot); err != nil || !published {
			t.Fatalf("publication %d = %t, %v", at, published, err)
		}
	}
	publish(1, 2)
	publish(2, 1)
	old, err := ReadCatalogue(root, socket)
	if err != nil {
		t.Fatal(err)
	}
	publish(3, 3)
	if accepted, err := AcceptRestoredGeneration(root, socket, old.Entries[1].ID, old.Protected); err != nil || accepted {
		t.Fatalf("stale restore changed concurrent protection: %t, %v", accepted, err)
	}
	current, err := ReadCatalogue(root, socket)
	if err != nil || current.Protected == nil || *current.Protected != current.Entries[2].ID {
		t.Fatalf("concurrent generation lost: %+v, %v", current, err)
	}
	if accepted, err := AcceptRestoredGeneration(root, socket, old.Entries[1].ID, current.Protected); err != nil || !accepted {
		t.Fatalf("current restore choice refused: %t, %v", accepted, err)
	}
	current, err = ReadCatalogue(root, socket)
	if err != nil || current.Protected == nil || *current.Protected != old.Entries[1].ID {
		t.Fatalf("accepted restore did not change protected generation: %+v, %v", current, err)
	}
}

// The members that a restore started capture the workspace themselves, so the
// lock is often held when the restore records its choice.
func TestWorkspaceRestoreAcceptanceWaitsForACaptureInFlight(t *testing.T) {
	root, socket, _ := namedFixture(t)
	snapshot, err := DecodeSnapshot(snapshotFixture(t, socket, 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	if published, err := PublishRecorded(root, snapshot); err != nil || !published {
		t.Fatalf("publication = %t, %v", published, err)
	}
	catalogue, err := ReadCatalogue(root, socket)
	if err != nil {
		t.Fatal(err)
	}
	capture, err := openPublicationStore(root, socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	if _, err := waitPublicationKey(ctx, root, digestHex([]byte(socket))); !errors.Is(err, ErrSnapshotBusy) {
		t.Fatalf("a lock that stays held = %v", err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(60 * time.Millisecond)
		capture.close()
	}()
	accepted, err := AcceptRestoredGeneration(root, socket, catalogue.Entries[0].ID, catalogue.Protected)
	<-released
	if err != nil || !accepted {
		t.Fatalf("the choice of a restore was not recorded: %t, %v", accepted, err)
	}
}
