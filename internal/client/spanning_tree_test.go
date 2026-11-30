package client

import (
	"reflect"
	"testing"
)

func TestParseRunningConfigSTPPortPriorities(t *testing.T) {
	cfg := `spanning-tree
spanning-tree priority 4
spanning-tree Trk1 priority 4
spanning-tree Trk2 priority 4
spanning-tree 1-3,5 priority 2
spanning-tree 7 admin-edge-port
spanning-tree 9 bpdu-protection priority 12
spanning-tree mode rapid-pvst
interface 1
   spanning-tree priority 1
   exit
`
	got, err := ParseRunningConfigSTPPortPriorities(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"Trk1": 4, "Trk2": 4, "1": 2, "2": 2, "3": 2, "5": 2, "9": 12}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if p := STPPortPriority(got, "7"); p != DefaultSTPPortPriority {
		t.Fatalf("port 7 priority = %d, want default", p)
	}
}

func TestParseRunningConfigSTPPortPrioritiesBadValue(t *testing.T) {
	if _, err := ParseRunningConfigSTPPortPriorities("spanning-tree 5 priority 16\n"); err == nil {
		t.Fatal("expected error for out-of-range priority")
	}
}

func TestSTPPortPriorityCommandRoundTrip(t *testing.T) {
	line := STPPortPriorityCommand("Trk1", 4)
	if line != "spanning-tree Trk1 priority 4" {
		t.Fatalf("command = %q", line)
	}
	got, err := ParseRunningConfigSTPPortPriorities(line)
	if err != nil || got["Trk1"] != 4 {
		t.Fatalf("round trip = %v, %v", got, err)
	}
}
