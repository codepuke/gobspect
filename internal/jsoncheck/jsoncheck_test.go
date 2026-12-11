package jsoncheck

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValid(t *testing.T) {
	t.Parallel()
	for _, s := range []string{`{}`, `[]`, `1`, `"a"`, ` {"a": [1, {"b": null}], "c": "]"} `, `[[[]]]`, `{"a":{}}`} {
		assert.True(t, Valid([]byte(s)), s)
		assert.True(t, json.Valid([]byte(s)), s)
	}
	for _, s := range []string{``, `{`, `[1,]`, `{"a"}`, `{"a":1,}`, `[1 2]`, `{1:2}`, `]`, `[}`, `"a`, `01`, `{} {}`, `[,1]`} {
		assert.False(t, Valid([]byte(s)), s)
	}
	deep := strings.Repeat(`{"a":[`, 20_000) + "1" + strings.Repeat(`]}`, 20_000)
	assert.True(t, Valid([]byte(deep)))
	assert.False(t, Valid([]byte(deep[:len(deep)-1])))
}
