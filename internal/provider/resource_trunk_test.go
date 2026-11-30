package provider

import (
	"reflect"
	"testing"
)

func TestValidateTrunkName(t *testing.T) {
	tests := map[string]struct {
		value   string
		wantErr bool
		errMsg  string
	}{
		"single digit": {
			value:   "trk1",
			wantErr: false,
		},
		"multiple digits": {
			value:   "trk12",
			wantErr: false,
		},
		"no digits": {
			value:   "trk",
			wantErr: true,
			errMsg:  "of the form trk<N>",
		},
		"wrong prefix": {
			value:   "trk1x",
			wantErr: true,
			errMsg:  "of the form trk<N>",
		},
		"empty": {
			value:   "",
			wantErr: true,
			errMsg:  "of the form trk<N>",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			checkDiags(t, stringDiags(trunkNameValidator(), "name", tc.value), tc.wantErr, tc.errMsg)
		})
	}
}

func TestValidateTrunkMode(t *testing.T) {
	tests := map[string]struct {
		value   string
		wantErr bool
		errMsg  string
	}{
		"trunk": {
			value:   "trunk",
			wantErr: false,
		},
		"lacp": {
			value:   "lacp",
			wantErr: false,
		},
		"wrong mode": {
			value:   "802.3ad",
			wantErr: true,
			errMsg:  `value must be one of`,
		},
		"uppercase": {
			value:   "LACP",
			wantErr: true,
			errMsg:  `value must be one of`,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			checkDiags(t, stringDiags(trunkModeValidator(), "mode", tc.value), tc.wantErr, tc.errMsg)
		})
	}
}

func TestTrunkPortConversion(t *testing.T) {
	// Read converts the parser's []string output to int64s for the ports
	// set; write converts them back to sorted canonical references.
	nums, err := trunkReadPorts([]string{"10", "9"})
	if err != nil {
		t.Fatalf("trunkReadPorts: %v", err)
	}
	if want := []int64{10, 9}; !reflect.DeepEqual(nums, want) {
		t.Fatalf("trunkReadPorts = %v, want %v", nums, want)
	}
	if got, want := trunkPortSet(nums), []string{"9", "10"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("trunkPortSet = %v, want %v", got, want)
	}
	if _, err := trunkReadPorts([]string{"Trk1"}); err == nil {
		t.Fatal("trunkReadPorts accepted a non-numeric port")
	}
}

func TestValidateTrunkPort(t *testing.T) {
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
			checkDiags(t, int64Diags(portValidator(), "ports", int64(tc.value)), tc.wantErr, tc.errMsg)
		})
	}
}
