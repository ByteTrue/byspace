package daemon

import (
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestInspectTailscaleNetworkRequiresInterfaceNameOrIPv6Prefix(t *testing.T) {
	cases := []struct {
		name      string
		input     []namedAddress
		addresses []string
		other     []string
	}{
		{
			name:      "shared range on another interface is not Tailscale",
			input:     []namedAddress{{name: "eth0", address: "100.101.102.103"}},
			addresses: nil,
			other:     []string{"100.101.102.103"},
		},
		{
			name:      "tailscale interface",
			input:     []namedAddress{{name: "tailscale0", address: "100.101.102.103"}},
			addresses: []string{"100.101.102.103"},
		},
		{
			name: "IPv6 prefix identifies the interface",
			input: []namedAddress{
				{name: "eth0", address: "100.101.102.103"},
				{name: "utun4", address: "100.120.121.122"},
				{name: "utun4", address: "fd7a:115c:a1e0::123"},
			},
			addresses: []string{"100.120.121.122"},
			other:     []string{"100.101.102.103"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := inspectTailscaleFromInterfaces(tc.input)
			if len(got.Addresses) != len(tc.addresses) {
				t.Fatalf("addresses = %v, want %v", got.Addresses, tc.addresses)
			}
			for i := range tc.addresses {
				if got.Addresses[i] != tc.addresses[i] {
					t.Fatalf("addresses = %v, want %v", got.Addresses, tc.addresses)
				}
			}
			if len(got.OtherAddresses) != len(tc.other) {
				t.Fatalf("other = %v, want %v", got.OtherAddresses, tc.other)
			}
			for _, address := range tc.other {
				if _, ok := got.OtherAddresses[address]; !ok {
					t.Fatalf("other missing %s: %v", address, got.OtherAddresses)
				}
			}
		})
	}
}

func TestDescribeListenStatusTailscaleStates(t *testing.T) {
	network := TailscaleNetwork{Addresses: []string{"100.101.102.103"}, OtherAddresses: map[string]struct{}{}}
	main := ListenTarget{Kind: "tcp", Host: "127.0.0.1", Port: 6767}
	status := DescribeListenStatus("127.0.0.1:6767", main, network, nil, false, "")
	tailscale := status.Tailscale
	if tailscale["state"] != "off" || tailscale["ip"] != "100.101.102.103" || tailscale["address"] != nil {
		t.Fatalf("off status = %+v", tailscale)
	}
	extra := "100.101.102.103:6767"
	status = DescribeListenStatus("127.0.0.1:6767,"+extra, main, network, []ListenerSnapshot{{Address: extra, State: "listening"}}, false, extra)
	if status.Tailscale["state"] != "on" || status.Tailscale["address"] != extra || status.Tailscale["disconnectsCurrentConnection"] != true {
		t.Fatalf("on status = %+v", status.Tailscale)
	}
	status = DescribeListenStatus("0.0.0.0:6767", ListenTarget{Kind: "tcp", Host: "0.0.0.0", Port: 6767}, network, nil, false, "")
	if status.Tailscale["state"] != "on" || status.Tailscale["lockedBy"] != "main" {
		t.Fatalf("wildcard main = %+v", status.Tailscale)
	}
	socketStatus := DescribeListenStatus("/tmp/byspace.sock", ListenTarget{Kind: "socket", Path: "/tmp/byspace.sock"}, network, nil, false, "")
	if socketStatus.Tailscale["state"] != "off" || socketStatus.Tailscale["lockedBy"] != "main" || socketStatus.Tailscale["mainIsSocket"] != true {
		t.Fatalf("socket status = %+v", socketStatus.Tailscale)
	}
	unavailable := DescribeListenStatus("127.0.0.1:6767", main, TailscaleNetwork{OtherAddresses: map[string]struct{}{}}, nil, false, "")
	if unavailable.Tailscale["state"] != "unavailable" || unavailable.Tailscale["ip"] != nil {
		t.Fatalf("unavailable status = %+v", unavailable.Tailscale)
	}
}

func TestPlanTailscaleChangeEnableDisableAndConfirmation(t *testing.T) {
	network := TailscaleNetwork{Addresses: []string{"100.101.102.103"}, OtherAddresses: map[string]struct{}{}}
	main := ListenTarget{Kind: "tcp", Host: "127.0.0.1", Port: 6767}
	plan, err := PlanTailscaleChange("127.0.0.1:6767", "", main, network, false, false, nil, "", true, false)
	if err != nil {
		t.Fatal(err)
	}
	want := "127.0.0.1:6767,100.101.102.103:6767"
	if plan.Listen != want || !reflect.DeepEqual(plan.DesiredExtras, []string{"100.101.102.103:6767"}) {
		t.Fatalf("enable plan = %+v", plan)
	}
	extra := "100.101.102.103:6767"
	extras := []ListenerSnapshot{{Address: extra, State: "listening"}}
	plan, err = PlanTailscaleChange("127.0.0.1:6767", want, main, network, false, false, extras, extra, false, false)
	if err != nil || !plan.ConfirmationRequired {
		t.Fatalf("disable without confirmation = %+v err=%v", plan, err)
	}
	plan, err = PlanTailscaleChange("127.0.0.1:6767", want, main, network, false, false, extras, extra, false, true)
	if err != nil || plan.ConfirmationRequired || plan.Listen != "127.0.0.1:6767" || len(plan.DesiredExtras) != 0 {
		t.Fatalf("confirmed disable = %+v err=%v", plan, err)
	}
	plan, err = PlanTailscaleChange("127.0.0.1:6767", want, main, network, false, false, extras, "", true, false)
	if err != nil || plan.ConfirmationRequired || plan.Listen != want {
		t.Fatalf("already enabled = %+v err=%v", plan, err)
	}
	if _, err := PlanTailscaleChange("127.0.0.1:6767", "", main, TailscaleNetwork{}, false, false, nil, "", true, false); err == nil {
		t.Fatal("enabling without Tailscale must fail")
	}
	if _, err := PlanTailscaleChange("127.0.0.1:6767", "", main, network, true, false, nil, "", true, false); err == nil {
		t.Fatal("launch override must be locked")
	}
}

func TestDaemonListenersExtraListenerServesAndRetries(t *testing.T) {
	blocker, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skipf("cannot bind 127.0.0.2: %v", err)
	}
	port := blocker.Addr().(*net.TCPAddr).Port
	address := net.JoinHostPort("127.0.0.2", strconvItoa(port))
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("shared")) })
	listeners := NewDaemonListeners(handler, "127.0.0.1:"+strconvItoa(port), false,
		func() ListenTarget {
			return ListenTarget{Kind: "tcp", Host: "127.0.0.1", Port: port}
		},
		func() TailscaleNetwork {
			return TailscaleNetwork{Addresses: []string{"127.0.0.2"}, OtherAddresses: map[string]struct{}{}}
		},
		25*time.Millisecond,
	)
	defer listeners.Stop()
	persisted := "127.0.0.1:" + strconvItoa(port) + "," + address
	if _, _, err := listeners.Apply(persisted); err != nil {
		t.Fatal(err)
	}
	status := listeners.Status("")
	if status.Tailscale["state"] != "waiting" {
		t.Fatalf("blocked listener status = %+v", status.Tailscale)
	}
	_ = blocker.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		status = listeners.RefreshStatus("")
		if status.Tailscale["state"] == "on" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("listener did not start: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	response, err := http.Get("http://" + address)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("status = %d", response.StatusCode)
	}
	plan, err := listeners.PrepareTailscaleChange(persisted, false, address, true)
	if err != nil {
		t.Fatal(err)
	}
	listeners.ApplyPlan(plan)
	if plan.Listen != "127.0.0.1:"+strconvItoa(port) {
		t.Fatalf("disable listen = %q", plan.Listen)
	}
}

func strconvItoa(value int) string {
	return net.JoinHostPort("x", "")[:0] + itoa(value)
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

var _ = httptest.NewServer
