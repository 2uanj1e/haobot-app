package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/store"
)

func TestAppCopy(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	ctx := t.Context()
	for id := int64(1); id <= 150; id++ {
		at := time.Unix(1700000000+id, 0)
		if id > 2 { // newTestEnv already assembled the first two messages.
			if _, err := e.store.SaveSegment(ctx, store.Segment{
				PDUHash: "sms-" + itoa(id), PDU: "p", Sender: "100", SentAt: at, ReceivedAt: at,
				Total: 1, Seq: 1, Body: "短信 <" + itoa(id) + ">", DeviceID: "card",
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.store.StartCall(ctx, store.CallRecord{DeviceID: "card", Number: "123", Direction: store.DirectionIn, Status: store.CallRinging, StartedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.store.AssemblePending(ctx, time.Now(), time.Hour, nil); err != nil {
		t.Fatal(err)
	}
	// Preserve the seen flag and transcript when changing just the summary below.
	if err := e.store.SaveCallNote(ctx, 120, "[]", `{"brief":"原小结"}`); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		update func() error
		remove func(context.Context, []int64) (int, error)
	}{
		{"messages", func() error { return e.store.MarkRead(ctx, []int64{120}, true) }, e.store.DeleteMessages},
		{"calls", func() error { return e.store.SaveCallNote(ctx, 120, "[]", `{"brief":"新小结"}`) }, e.store.DeleteCalls},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/api/app/" + tc.name
			get := func(path string, out any) {
				t.Helper()
				if status := e.call(t, "GET", path, nil, out); status != 200 {
					t.Fatalf("GET %s: HTTP %d", path, status)
				}
			}
			type block struct {
				ID   int64
				Hash string
			}
			manifest := func() []block {
				t.Helper()
				var got struct{ Blocks []block }
				get(path, &got)
				if got.Blocks == nil {
					t.Fatal("blocks must be an array")
				}
				return got.Blocks
			}
			blocks := manifest()
			if len(blocks) != 2 || blocks[0].ID != 0 || blocks[1].ID != 1 {
				t.Fatalf("expected blocks 0 and 1, got %v", blocks)
			}

			var list struct{ Items []map[string]any }
			get("/api/"+tc.name+"?pageSize=150", &list)
			if len(list.Items) != 150 {
				t.Fatalf("regular list: got %d rows", len(list.Items))
			}
			byID := map[int64]map[string]any{}
			for _, row := range list.Items {
				byID[int64(row["id"].(float64))] = row
			}
			var ids []int64
			for i, b := range blocks {
				var body struct{ Items json.RawMessage }
				get(path+"/"+itoa(b.ID), &body)
				sum := sha256.Sum256(body.Items)
				if b.Hash != hex.EncodeToString(sum[:8]) {
					t.Fatalf("block %d hash does not match its items", b.ID)
				}
				var rows []map[string]any
				if err := json.Unmarshal(body.Items, &rows); err != nil {
					t.Fatal(err)
				}
				if len(rows) != []int{99, 51}[i] {
					t.Fatalf("block %d: got %d rows", b.ID, len(rows))
				}
				for _, row := range rows {
					id := int64(len(ids) + 1)
					if !reflect.DeepEqual(row, byID[id]) {
						t.Fatalf("block %d: row for id %d differs from regular list or out of order", b.ID, id)
					}
					ids = append(ids, id)
				}
			}
			if err := tc.update(); err != nil {
				t.Fatal(err)
			}
			changed := manifest()
			if len(changed) != 2 || changed[0] != blocks[0] || changed[1].ID != 1 || changed[1].Hash == blocks[1].Hash {
				t.Fatalf("expected only block 1 hash to change: %v -> %v", blocks, changed)
			}
			remove := func(ids []int64) {
				t.Helper()
				n, err := tc.remove(ctx, ids)
				if err != nil || n != len(ids) {
					t.Fatalf("removed %d of %d rows, err=%v", n, len(ids), err)
				}
			}
			remove(ids[:99])
			if got := manifest(); !reflect.DeepEqual(got, changed[1:]) {
				t.Fatalf("after deleting block 0: %v", got)
			}
			var empty struct{ Items []json.RawMessage }
			get(path+"/0", &empty)
			if empty.Items == nil || len(empty.Items) != 0 {
				t.Fatal("absent block must return empty items array")
			}
			remove(ids[99:])
			if got := manifest(); len(got) != 0 {
				t.Fatalf("expected empty manifest: %v", got)
			}
			for _, invalid := range []string{"-1", "word", "1.5"} {
				if status := e.call(t, "GET", path+"/"+invalid, nil, nil); status != 400 {
					t.Errorf("block %q: HTTP %d", invalid, status)
				}
			}
		})
	}
}
