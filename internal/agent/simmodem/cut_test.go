package simmodem

import (
	"net/http/httptest"
	"testing"
)

func TestCutOnlyAudio(t *testing.T) {
	h := NewHub(1)
	var cut []bool
	handler := ControlHandler(h, func(id string, pause bool) {
		if id != h.Device("sim0").IMEI() {
			t.Fatal("wrong modem")
		}
		cut = append(cut, pause)
	})
	for _, a := range []string{"cut-audio", "restore-audio"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "http://127.0.0.1:9192/devices/sim0/"+a, nil))
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	if len(cut) != 2 || !cut[0] || cut[1] {
		t.Fatal("audio control")
	}
}
