package provider

import (
	"strings"
	"testing"
)

func TestValidateHostname(t *testing.T) {
	tests := map[string]struct {
		value   string
		wantErr bool
		errMsg  string
	}{
		"simple": {
			value:   "core0",
			wantErr: false,
		},
		"with dot": {
			value:   "core-rtr-01.internal",
			wantErr: false,
		},
		"with underscore": {
			value:   "switch_1",
			wantErr: false,
		},
		"with hyphens": {
			value:   "core-rtr-01",
			wantErr: false,
		},
		"single character": {
			value:   "a",
			wantErr: false,
		},
		"max length": {
			value:   strings.Repeat("a", 63),
			wantErr: false,
		},
		"empty": {
			value:   "",
			wantErr: true,
			errMsg:  "must not be empty",
		},
		"too long": {
			value:   strings.Repeat("a", 64),
			wantErr: true,
			errMsg:  "63 characters or fewer",
		},
		"leading hyphen": {
			value:   "-core0",
			wantErr: true,
			errMsg:  "start and end with an alphanumeric",
		},
		"leading dot": {
			value:   ".core0",
			wantErr: true,
			errMsg:  "start and end with an alphanumeric",
		},
		"trailing hyphen": {
			value:   "core0-",
			wantErr: true,
			errMsg:  "start and end with an alphanumeric",
		},
		"space": {
			value:   "idf 02",
			wantErr: true,
			errMsg:  "start and end with an alphanumeric",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			checkDiags(t, stringDiags(stringFunc{check: validateHostname}, "hostname", tc.value), tc.wantErr, tc.errMsg)
		})
	}
}
