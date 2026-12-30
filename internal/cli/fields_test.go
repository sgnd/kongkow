package cli

import (
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite data-fields.json from the types the commands print")

// fields are the fields of a map a command prints.
type fields []string

// printed is what each command puts in data: a value of each type it prints,
// or the fields of each map it prints. PROVIDER stands for every provider
// and KIND for every kind of credential. TestDataFieldsFileIsCurrent writes their
// fields into data-fields.json, which kongkow schema lists.
var printed = map[string][]any{
	"agent skill install":       {installResult{}},
	"agent skill uninstall":     {skillResult{}},
	"audit check":               {auditCheckResult{}},
	"audit export":              {fields{"file", "entries", "action"}},
	"audit list":                {auditResult{}},
	"bookmark add":              {fields{"name", "action"}},
	"bookmark edit":             {fields{"name", "action"}},
	"bookmark list":             {bookmarkListResult{}},
	"bookmark remove":           {fields{"name", "action"}},
	"bookmark rename":           {fields{"name", "new", "action"}},
	"bookmark show":             {bookmarkView{}},
	"channel PROVIDER add":      {fields{"name", "provider", "action"}},
	"channel PROVIDER edit":     {fields{"name", "provider", "action"}},
	"channel PROVIDER feed":     {feedResult{}, fields{"channel", "provider", "action"}},
	"channel PROVIDER info":     {infoResult{}, fields{"channel", "provider", "action"}},
	"channel PROVIDER messages": {conversationsResult{}, messagesResult{}, fields{"channel", "provider", "action"}},
	"channel PROVIDER reply":    {replyResult{}, commentReplyResult{}, fields{"channel", "provider", "conversation", "action"}, fields{"channel", "provider", "comment", "action"}},
	"channel PROVIDER list":     {channelListResult{}},
	"channel PROVIDER remove":   {removedResult{}},
	"channel PROVIDER rename":   {fields{"name", "new", "provider", "action"}},
	"channel PROVIDER show":     {channelView{}},
	"channel PROVIDER test":     {testRow{}},
	"config get":                {settingRow{}},
	"config set":                {settingRow{}},
	"config show":               {configShowResult{}},
	"credential KIND add":       {fields{"name", "kind", "provider", "host", "action"}},
	"credential KIND edit":      {fields{"name", "kind", "provider", "host", "action"}},
	"credential KIND list":      {credentialListResult{}},
	"credential KIND remove":    {fields{"name", "action"}},
	"credential KIND rename":    {fields{"name", "new", "action"}},
	"credential KIND show":      {credentialRow{}},
	"credential list":           {credentialListResult{}},
	"doctor":                    {doctorReport{}},
	"group create":              {fields{"name", "action"}},
	"group edit":                {fields{"name", "action"}},
	"group list":                {groupListResult{}},
	"group remove":              {fields{"name", "action"}},
	"group rename":              {fields{"name", "new", "action"}},
	"group show":                {groupView{}},
	"list":                      {listResult{}},
	"post create":               {fields{"name", "action"}},
	"post edit":                 {fields{"name", "action"}},
	"post list":                 {postListResult{}},
	"post publish":              {publishResult{}},
	"post remove":               {fields{"name", "action"}},
	"post rename":               {fields{"name", "new", "action"}},
	"post show":                 {postView{}},
	"schedule edit":             {fields{"id", "at", "action"}},
	"schedule list":             {itemListResult{}},
	"schedule remove":           {fields{"id", "action"}},
	"schedule show":             {itemView{}},
	"schedule start":            {roundResult{}},
	"schedule stop":             {fields{"action"}},
	"schedule retry":            {publishResult{}},
	"schema":                    {schemaResult{}},
	"source add":                {fields{"name", "action"}},
	"source pull":               {sourceResult{}},
	"source list":               {sourceListResult{}},
	"source remove":             {fields{"name", "action"}},
	"source show":               {sourceView{}},
	"status":                    {statusResult{}},
	"comments":                  {commentsResult{}, fields{"channels", "action"}},
	"test":                      {testResult{}},
	"version":                   {versionInfo{}},
}

// fieldsOf are the fields of what the command at key prints, sorted: a
// field inside a list is written list[].field, one inside an object
// object.field. A field that is a map is listed alone; its keys vary.
func fieldsOf(key string) []string {
	set := map[string]bool{}
	for _, v := range printed[key] {
		if f, ok := v.(fields); ok {
			for _, n := range f {
				set[n] = true
			}
			continue
		}
		addFields(reflect.TypeOf(v), "", set)
	}
	list := make([]string, 0, len(set))
	for f := range set {
		list = append(list, f)
	}
	slices.Sort(list)
	return list
}

var timeType = reflect.TypeFor[time.Time]()

// addFields adds the JSON fields of t, each after prefix, as encoding/json
// writes them: by tag name, an untagged embedded struct's fields in place.
func addFields(t reflect.Type, prefix string, set map[string]bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || t == timeType {
		return
	}
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if f.Anonymous && name == "" {
			addFields(f.Type, prefix, set)
			continue
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		path, ft := prefix+name, f.Type
		set[path] = true
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
			path, ft = path+"[]", ft.Elem()
		}
		addFields(ft, path+".", set)
	}
}

// data-fields.json holds the fields of the types the commands print. Run
// `go test ./internal/cli -run TestDataFieldsFileIsCurrent -update` after
// changing one.
func TestDataFieldsFileIsCurrent(t *testing.T) {
	want := map[string][]string{}
	for key := range printed {
		want[key] = fieldsOf(key)
	}
	b, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if *update {
		if err := os.WriteFile("data-fields.json", b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if string(b) != string(dataFieldsJSON) {
		t.Fatal("data-fields.json is not what the commands print; run this test with -update")
	}
}
