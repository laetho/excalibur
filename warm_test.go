package main

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestCollabWarmStoresAndForgets(t *testing.T) {
	app := newApp()
	docID := legacyDocumentID("bucket", "board.excalidraw")

	// A non-zero sequence stores the position.
	if err := app.CollabWarm("nats:a", "bucket", docID, "42"); err != nil {
		t.Fatal(err)
	}
	entry, ok := app.warm[docID]
	if !ok || entry.sourceID != "nats:a" || entry.bucket != "bucket" || entry.sequence != 42 {
		t.Fatalf("warm entry = %+v, ok=%v", entry, ok)
	}

	// A zero sequence forgets the document.
	if err := app.CollabWarm("nats:a", "bucket", docID, "0"); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.warm[docID]; ok {
		t.Fatal("zero sequence did not forget the document")
	}

	// An unparseable sequence also forgets the document.
	if err := app.CollabWarm("nats:a", "bucket", docID, "42"); err != nil {
		t.Fatal(err)
	}
	if err := app.CollabWarm("nats:a", "bucket", docID, "not-a-number"); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.warm[docID]; ok {
		t.Fatal("unparseable sequence did not forget the document")
	}

	// An invalid document id is a no-op.
	if err := app.CollabWarm("nats:a", "bucket", "invalid", "42"); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.warm["invalid"]; ok {
		t.Fatal("invalid document id was stored")
	}

	// localSourceID is a no-op.
	if err := app.CollabWarm(localSourceID, "bucket", docID, "42"); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.warm[docID]; ok {
		t.Fatal("local source stored a warm entry")
	}

	// An empty bucket is a no-op.
	if err := app.CollabWarm("nats:a", "", docID, "42"); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.warm[docID]; ok {
		t.Fatal("empty bucket stored a warm entry")
	}
}

func TestCollabWarmPrunesExpired(t *testing.T) {
	app := newApp()
	docA := legacyDocumentID("bucket", "board-a.excalidraw")
	docB := legacyDocumentID("bucket", "board-b.excalidraw")
	docC := legacyDocumentID("bucket", "board-c.excalidraw")

	// A stale entry is pruned when a new position is stored, so a long session
	// does not accumulate one entry per board ever visited.
	app.warm[docA] = warmDocument{sourceID: "nats:a", bucket: "bucket", sequence: 1, at: time.Now().Add(-2 * warmDocumentTTL)}
	app.warm[docB] = warmDocument{sourceID: "nats:a", bucket: "bucket", sequence: 2, at: time.Now()}
	if err := app.CollabWarm("nats:a", "bucket", docC, "3"); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.warm[docA]; ok {
		t.Fatal("expired warm entry was not pruned")
	}
	if _, ok := app.warm[docB]; !ok {
		t.Fatal("fresh warm entry was pruned")
	}
	if entry, ok := app.warm[docC]; !ok || entry.sequence != 3 {
		t.Fatalf("new warm entry = %+v, ok=%v", entry, ok)
	}
}

func TestWarmEntryExpires(t *testing.T) {
	app := newApp()
	store := testStore(t)
	docID := legacyDocumentID("bucket", "board.excalidraw")
	store.activeSource = "nats:a"
	store.activeGroup = "bucket"
	store.boards = []Board{{ID: "board.excalidraw", Name: "Board", DocumentID: docID}}
	store.selection = "board.excalidraw"
	app.store = store

	// A stale entry is dropped and the board falls through to the cold path
	// (which needs a NATS server, so openSelectedLocked reports the failure).
	app.warm[docID] = warmDocument{sourceID: "nats:a", bucket: "bucket", sequence: 42, at: time.Now().Add(-2 * warmDocumentTTL)}
	app.mu.Lock()
	err := app.openSelectedLocked()
	app.mu.Unlock()
	if err == nil {
		t.Fatal("openSelectedLocked should fail without a NATS server")
	}
	if _, ok := app.warm[docID]; ok {
		t.Fatal("a stale warm entry was not deleted")
	}

	// A fresh entry is kept: the warm branch uses it instead of the cold path.
	app.warm[docID] = warmDocument{sourceID: "nats:a", bucket: "bucket", sequence: 42, at: time.Now()}
	app.mu.Lock()
	_ = app.openSelectedLocked()
	app.mu.Unlock()
	if _, ok := app.warm[docID]; !ok {
		t.Fatal("a fresh warm entry was deleted")
	}
}

func TestWarmInvalidation(t *testing.T) {
	app := newApp()
	docA := legacyDocumentID("bucket-a", "board-a.excalidraw")
	docB := legacyDocumentID("bucket-b", "board-b.excalidraw")
	app.warm[docA] = warmDocument{sourceID: "nats:a", bucket: "bucket-a", sequence: 1, at: time.Now()}
	app.warm[docB] = warmDocument{sourceID: "nats:b", bucket: "bucket-b", sequence: 2, at: time.Now()}

	// Dropping by source removes only that server's entries.
	app.mu.Lock()
	app.deleteWarmForSourceLocked("nats:a")
	app.mu.Unlock()
	if _, ok := app.warm[docA]; ok {
		t.Fatal("source invalidation did not drop the entry")
	}
	if _, ok := app.warm[docB]; !ok {
		t.Fatal("source invalidation dropped an unrelated entry")
	}

	// Dropping by source+bucket removes only that bucket's entries.
	app.warm[docA] = warmDocument{sourceID: "nats:a", bucket: "bucket-a", sequence: 1, at: time.Now()}
	app.mu.Lock()
	app.deleteWarmForBucketLocked("nats:a", "bucket-a")
	app.mu.Unlock()
	if _, ok := app.warm[docA]; ok {
		t.Fatal("bucket invalidation did not drop the entry")
	}
	if _, ok := app.warm[docB]; !ok {
		t.Fatal("bucket invalidation dropped an unrelated entry")
	}
}

// A warm reopen resumes its consumer at the remembered stream sequence. If that
// update was compacted away, JetStream starts at the oldest survivor and the
// consumer-delivery counter still looks contiguous, so the renderer cannot
// detect the hole itself: CollabJoin must report it instead.
func TestCollabJoinReportsLostBaseline(t *testing.T) {
	serverURL := os.Getenv("EXCALIBUR_TEST_NATS_URL")
	if serverURL == "" {
		t.Skip("set EXCALIBUR_TEST_NATS_URL to a server URL or 'spawn' to run the JetStream integration test")
	}
	serverURL = resolveTestNATS(t, serverURL)

	store := testStore(t)
	store.prefs.NatsServers = []NatsServerConfig{{ID: "test", Name: "test", URL: serverURL}}
	store.activeSource = "nats:test"
	store.activeGroup = "bucket"
	app := newApp()
	app.store = store

	// A freshly spawned server accepts connections a moment after it starts.
	var client *natsClient
	var err error
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		client, err = connectNATS(NatsServerConfig{ID: "test", Name: "test", URL: serverURL})
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if client == nil {
		t.Fatalf("connect to integration server: %v", err)
	}
	defer client.close()
	store.setClient("test", client)
	bucket := fmt.Sprintf("warm-%d", time.Now().UnixNano())
	documentID, err := newDocumentID()
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.ensureCollabStream(bucket)
	if err != nil {
		t.Fatal(err)
	}
	subject := collabUpdateSubject(bucket, documentID)
	var sequences []uint64
	for round := 0; round < 3; round++ {
		ack, err := client.js.Publish(subject, []byte(`{"type":"scene","from":"peer","elements":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		sequences = append(sequences, ack.Sequence)
	}

	// The retained log still covers the baseline, so resuming there is safe.
	warm, err := app.CollabJoin("nats:test", bucket, documentID, "peer:warm", strconv.FormatUint(sequences[0], 10))
	if err != nil {
		t.Fatal(err)
	}
	if !warm.BaselineRetained {
		t.Fatal("a baseline that is still retained was reported as lost")
	}
	if err := app.CollabLeave("nats:test", bucket, documentID, "peer:warm"); err != nil {
		t.Fatal(err)
	}

	// Compaction covered the baseline with a snapshot and purged the updates it
	// made redundant. A warm reopen from there must not pretend it can resume.
	for _, sequence := range sequences[:2] {
		if err := client.js.DeleteMsg(stream, sequence); err != nil {
			t.Fatal(err)
		}
	}
	lost, err := app.CollabJoin("nats:test", bucket, documentID, "peer:lost", strconv.FormatUint(sequences[0], 10))
	if err != nil {
		t.Fatal(err)
	}
	if lost.BaselineRetained {
		t.Fatal("a baseline that was purged still reported as retained; a warm reopen would silently lose updates")
	}
	if err := app.CollabLeave("nats:test", bucket, documentID, "peer:lost"); err != nil {
		t.Fatal(err)
	}

	// A baseline ahead of the log (nothing arrived while the board was closed)
	// is simply up to date, not a gap.
	future, err := app.CollabJoin("nats:test", bucket, documentID, "peer:future", strconv.FormatUint(sequences[2], 10))
	if err != nil {
		t.Fatal(err)
	}
	if !future.BaselineRetained {
		t.Fatal("an up-to-date baseline was reported as lost")
	}
	if err := app.CollabLeave("nats:test", bucket, documentID, "peer:future"); err != nil {
		t.Fatal(err)
	}
}
