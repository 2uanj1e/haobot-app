package web

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/f0rmatting/haobot/internal/agent/store"
)

func (s *Server) copyMessages() http.HandlerFunc {
	return appCopy(s, func(ctx context.Context) ([]store.Message, int, error) {
		return s.Store.ListMessages(ctx, store.Filter{}, -1, 0)
	}, func(m store.Message) int64 { return m.ID }, s.toMessageJSON)
}

func (s *Server) copyCalls() http.HandlerFunc {
	return appCopy(s, func(ctx context.Context) ([]store.CallRecord, int, error) {
		return s.Store.ListCalls(ctx, "", "", -1, 0)
	}, func(c store.CallRecord) int64 { return c.ID }, func(_ context.Context, c store.CallRecord) callRecordJSON {
		return s.toCallRecordJSON(c)
	})
}

type copyBlock struct {
	ID   int64  `json:"id"`
	Hash string `json:"hash"`
}

// appCopy builds either a manifest of the occupied ID ranges or the public rows
// for one range. Hash exactly the JSON array returned by the block endpoint.
func appCopy[Row, Item any](s *Server, list func(context.Context) ([]Row, int, error), id func(Row) int64, convert func(context.Context, Row) Item) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const blockSize = 100
		var want int64 = -1 // manifest
		if raw := r.PathValue("block"); raw != "" {
			n, err := strconv.ParseUint(raw, 10, 63)
			if err != nil {
				writeError(w, http.StatusBadRequest, "无效的分段编号")
				return
			}
			want = int64(n)
		}
		ctx := r.Context()
		rows, _, err := list(ctx)
		if err != nil {
			s.serverError(w, err)
			return
		}
		slices.SortFunc(rows, func(a, b Row) int { return cmp.Compare(id(a), id(b)) })
		blocks := []copyBlock{}
		for len(rows) > 0 {
			block := id(rows[0]) / blockSize
			end := 1
			for end < len(rows) && id(rows[end])/blockSize == block {
				end++
			}
			group := rows[:end]
			rows = rows[end:]
			if want >= 0 && block != want {
				continue
			}
			items := make([]Item, len(group))
			for i, row := range group {
				items[i] = convert(ctx, row)
			}
			if block == want {
				writeJSON(w, http.StatusOK, map[string]any{"items": items})
				return
			}
			raw, err := json.Marshal(items)
			if err != nil {
				s.serverError(w, err)
				return
			}
			sum := sha256.Sum256(raw)
			blocks = append(blocks, copyBlock{ID: block, Hash: hex.EncodeToString(sum[:8])})
		}
		if want >= 0 {
			writeJSON(w, http.StatusOK, map[string]any{"items": []Item{}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"blocks": blocks})
	}
}
