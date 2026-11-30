package provider

import (
	"reflect"
	"testing"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

func TestBuildInterfaceList(t *testing.T) {
	ports := []client.InterfaceCounters{
		{Port: "24"},
		{Port: "10", Trunk: "Trk1"},
		{Port: "1"},
		{Port: "9", Trunk: "Trk1"},
	}
	names := map[int]client.InterfaceConfig{
		24: {Port: 24, Name: "OPTIMUX-TIE"},
	}
	trunks := map[string]client.TrunkConfig{
		"trk2": {Name: "trk2", Ports: []string{"30"}},
		"trk1": {Name: "trk1", Ports: []string{"9", "10"}},
	}
	states := map[int]interfaceState{
		1:  {running: true},
		24: {shutdown: true},
		10: {running: true},
	}

	got, err := buildInterfaceList(ports, names, trunks, states)
	if err != nil {
		t.Fatalf("buildInterfaceList: %v", err)
	}
	want := []interfaceListEntry{
		{Name: "", Number: 1, Type: "physical", Running: true},
		{Name: "OPTIMUX-TIE", Number: 24, Type: "physical", Shutdown: true},
		{Name: "", Number: 9, Type: "trunk-member"},
		{Name: "", Number: 10, Type: "trunk-member", Running: true},
		{Name: "trk1", Number: 0, Type: "logical", Running: true},
		{Name: "trk2", Number: 0, Type: "logical"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildInterfaceList =\n%+v\nwant\n%+v", got, want)
	}
}

func TestBuildInterfaceListBadPort(t *testing.T) {
	_, err := buildInterfaceList([]client.InterfaceCounters{{Port: "A1"}}, nil, nil, nil)
	if err == nil {
		t.Fatal("expected error for non-numeric port, got nil")
	}
}
