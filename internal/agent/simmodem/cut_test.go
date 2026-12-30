package simmodem

import (
	"net/http/httptest"
	"slices"
	"testing"
)

func TestCutOnlyAudio(t *testing.T) {
	h := NewHub(1)
	var did []string
	handler := ControlHandler(h, func(id, action string) {
		if id != h.Device("sim0").IMEI() {
			t.Fatal("wrong modem")
		}
		did = append(did, action)
	})
	actions := []string{"cut-audio", "choke-audio", "restore-audio"}
	for _, a := range actions {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "http://127.0.0.1:9192/devices/sim0/"+a, nil))
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	if !slices.Equal(did, actions) {
		t.Fatal(did)
	}
}
