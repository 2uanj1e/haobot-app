package pdu

import (
	"sync"
	"testing"

	"github.com/warthog618/sms"
)

// SMS are decoded and encoded on several goroutines; run with -race.
func TestTablesAreBuiltFirst(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := Decode("07911326040000F0040B911346610089F60000208062917314080AE8329BFD4697D9EC37"); err != nil {
				t.Error(err)
			}
			if _, err := sms.Encode([]byte("hello [€]"), sms.To("10086"), sms.WithAllCharsets); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
