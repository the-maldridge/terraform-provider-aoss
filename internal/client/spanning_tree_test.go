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

func TestParseRunningConfigSTPGlobal(t *testing.T) {
	tests := map[string]struct {
		cfg  string
		want STPGlobal
	}{
		"off, defaults":  {"spanning-tree Trk1 priority 4\n", STPGlobal{Priority: 8, Mode: "mstp"}},
		"on":             {"spanning-tree\nspanning-tree Trk1 priority 4\n", STPGlobal{Enabled: true, Priority: 8, Mode: "mstp"}},
		"priority":       {"spanning-tree Trk1 priority 4\nspanning-tree priority 12\n", STPGlobal{Priority: 12, Mode: "mstp"}},
		"rapid-pvst":     {"spanning-tree\nspanning-tree mode rapid-pvst\n", STPGlobal{Enabled: true, Priority: 8, Mode: "rapid-pvst"}},
		"indented":       {"interface 1\n   spanning-tree\n   exit\n", STPGlobal{Priority: 8, Mode: "mstp"}},
		"other settings": {"spanning-tree 7 admin-edge-port\nspanning-tree config-name \"x\"\n", STPGlobal{Priority: 8, Mode: "mstp"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := ParseRunningConfigSTPGlobal(tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	for _, bad := range []string{"spanning-tree priority 16\n", "spanning-tree priority x\n", "spanning-tree mode\n"} {
		if _, err := ParseRunningConfigSTPGlobal(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
	// The bridge priority line is not a port priority.
	ports, err := ParseRunningConfigSTPPortPriorities("spanning-tree priority 12\nspanning-tree Trk1 priority 4\n")
	if err != nil || !reflect.DeepEqual(ports, map[string]int{"Trk1": 4}) {
		t.Fatalf("port priorities = %v, %v", ports, err)
	}
}

func TestBuildSTPGlobalConfig(t *testing.T) {
	off := STPGlobal{Priority: 8, Mode: "mstp"}
	tests := map[string]struct {
		current, desired STPGlobal
		want             string
	}{
		"enable":                     {off, STPGlobal{Enabled: true, Priority: 8}, "spanning-tree"},
		"enable with priority first": {off, STPGlobal{Enabled: true, Priority: 4}, "spanning-tree priority 4\nspanning-tree"},
		"disable and reset priority": {STPGlobal{Enabled: true, Priority: 4}, off, "no spanning-tree\nspanning-tree priority 8"},
		"priority only":              {STPGlobal{Enabled: true, Priority: 8}, STPGlobal{Enabled: true, Priority: 12}, "spanning-tree priority 12"},
		"no change":                  {STPGlobal{Enabled: true, Priority: 4}, STPGlobal{Enabled: true, Priority: 4}, ""},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := BuildSTPGlobalConfig(tc.current, tc.desired); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
