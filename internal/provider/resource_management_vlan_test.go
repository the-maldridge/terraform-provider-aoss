package provider

import (
	"testing"
)

func TestValidateVLANID(t *testing.T) {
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
			value:   30,
			wantErr: false,
		},
		"max": {
			value:   4094,
			wantErr: false,
		},
		"below min": {
			value:   0,
			wantErr: true,
			errMsg:  "between 1 and 4094",
		},
		"negative": {
			value:   -1,
			wantErr: true,
			errMsg:  "between 1 and 4094",
		},
		"above max": {
			value:   4095,
			wantErr: true,
			errMsg:  "between 1 and 4094",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			checkDiags(t, int64Diags(vlanIDValidator(), "vlan_id", int64(tc.value)), tc.wantErr, tc.errMsg)
		})
	}
}
