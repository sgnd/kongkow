package cli

import (
	_ "embed"
	"encoding/json"
	"strings"
)

// dataFieldsJSON is the fields of the data of each command, by dataKey. A
// test makes it from the types the commands print (fields_test.go).
//
//go:embed data-fields.json
var dataFieldsJSON []byte

var dataFieldsOf = func() map[string][]string {
	m := map[string][]string{}
	if err := json.Unmarshal(dataFieldsJSON, &m); err != nil {
		panic("data-fields.json does not read")
	}
	return m
}()

// dataKey is the key of path in printed: the provider of a channel command
// and the kind of a credential command become PROVIDER and KIND.
func dataKey(path string) string {
	w := strings.Fields(path)
	if len(w) == 3 && (w[0] == "channel" || w[0] == "credential") {
		w[1] = map[string]string{"channel": "PROVIDER", "credential": "KIND"}[w[0]]
	}
	return strings.Join(w, " ")
}

// dataFields are the fields of what the command at path prints, sorted: a
// field inside a list is written list[].field, one inside an object
// object.field. A field that is a map is listed alone; its keys vary.
func dataFields(path string) []string { return dataFieldsOf[dataKey(path)] }
