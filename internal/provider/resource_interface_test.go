package provider

import (
	"testing"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

func TestValidateInterfaceNumber(t *testing.T) {
	tests := map[string]struct {
		value   int
		wantErr bool
		errMsg  string
	}{
		"min": {
			value:   1,
			wantErr: false,
		},
		"typical": {
			value:   24,
			wantErr: false,
		},
		"max": {
			value:   255,
			wantErr: false,
		},
		"below min": {
			value:   0,
			wantErr: true,
			errMsg:  "between 1 and 255",
		},
		"above max": {
			value:   256,
			wantErr: true,
			errMsg:  "between 1 and 255",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			checkDiags(t, int64Diags(portValidator(), "interface", int64(tc.value)), tc.wantErr, tc.errMsg)
		})
	}
}

func TestBuildInterfaceDeleteBlock(t *testing.T) {
	tests := map[string]struct {
		port    int
		current *client.InterfaceConfig
		want    string
	}{
		"name and shutdown": {
			port:    5,
			current: &client.InterfaceConfig{Port: 5, Name: "UP", Shutdown: true},
			want:    "interface 5\nno name\nenable\nexit",
		},
		"name only": {
			port:    24,
			current: &client.InterfaceConfig{Port: 24, Name: "OPTIMUX-TIE"},
			want:    "interface 24\nno name\nexit",
		},
		"shutdown only": {
			port:    5,
			current: &client.InterfaceConfig{Port: 5, Shutdown: true},
			want:    "interface 5\nenable\nexit",
		},
		"nothing to clear": {
			port:    5,
			current: &client.InterfaceConfig{Port: 5},
			want:    "",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := buildInterfaceDeleteBlock(tc.port, tc.current)
			if got != tc.want {
				t.Fatalf("buildInterfaceDeleteBlock = %q, want %q", got, tc.want)
			}
		})
	}
}
