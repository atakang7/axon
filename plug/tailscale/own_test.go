package tailscale

import (
	"context"
	"reflect"
	"testing"
)

func TestOnlyDevicesOfTheSameUserAreOwn(t *testing.T) {
	status := `{"Self":{"UserID":1},"Peer":{
		"lab":{"UserID":1,"TailscaleIPs":["100.64.0.2","fd7a:115c:a1e0::2"]},
		"colleague":{"UserID":2,"TailscaleIPs":["100.64.0.3"]},
		"server":{"UserID":1,"Tags":["tag:prod"],"TailscaleIPs":["100.64.0.4"]},
		"shared":{"UserID":1,"ShareeNode":true,"TailscaleIPs":["100.64.0.5"]}}}`
	d := Discovery{StatusJSON: func(context.Context) ([]byte, error) { return []byte(status), nil }}
	own, err := d.OwnIPs(context.Background())
	if err != nil || !reflect.DeepEqual(own, map[string]bool{"100.64.0.2": true, "fd7a:115c:a1e0::2": true}) {
		t.Errorf("%v %v", own, err)
	}
}
