package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeSQLiteDSNConfiguresModerncBusyTimeout(t *testing.T) {
	tests := []struct {
		name string
		dsn  string
		want string
	}{
		{name: "bare path", dsn: "new-api.db", want: "new-api.db?_pragma=busy_timeout(30000)"},
		{name: "existing query", dsn: "new-api.db?mode=rwc", want: "new-api.db?mode=rwc&_pragma=busy_timeout(30000)"},
		{name: "explicit timeout", dsn: "new-api.db?_pragma=busy_timeout(5000)", want: "new-api.db?_pragma=busy_timeout(5000)"},
		{name: "encoded explicit timeout", dsn: "new-api.db?_pragma=busy_timeout%3D5000", want: "new-api.db?_pragma=busy_timeout%3D5000"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, normalizeSQLiteDSN(test.dsn))
		})
	}
}
