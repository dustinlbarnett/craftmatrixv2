package contracts

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func load(t *testing.T, b []byte) *openapi3.T {
	d, err := openapi3.NewLoader().LoadFromData(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return d
}

func operations(d *openapi3.T) (ids []string) {
	for _, p := range d.Paths.Map() {
		for _, o := range p.Operations() {
			ids = append(ids, o.OperationID)
		}
	}
	return
}

func enum(d *openapi3.T, schema string, props ...string) (out []string) {
	s := d.Components.Schemas[schema].Value
	for _, p := range props {
		s = s.Properties[p].Value
	}
	for _, v := range s.Enum {
		out = append(out, v.(string))
	}
	slices.Sort(out)
	return
}

// schema is every migration in order.
var schema = Schema + SchemaBackups + SchemaBackupStorage + SchemaAgentUpdates + SchemaVersionChanges + SchemaSharedPlayers + SchemaAlerts + SchemaTrustedDevices + SchemaModpacks + SchemaPacks + SchemaWorlds + SchemaBackupModpacks + SchemaBedrock + SchemaBedrockPlayers + SchemaLobbies + SchemaServerPacks + SchemaFirewalledHosts + SchemaServerSpeed + SchemaMoreSchedules + SchemaMoves + SchemaNeoForge + SchemaServerAccess + SchemaLagAlerts + SchemaRestoreParts + SchemaPlayerHistory

// sqlEnum reads the values of a column from the last statement that sets them.
func sqlEnum(t *testing.T, table, column string) (out []string) {
	body := regexp.MustCompile(`(?s)CREATE TABLE ` + table + ` \(.*?\n\);`).FindString(schema)
	for _, change := range regexp.MustCompile(`(?s)ALTER TABLE `+table+`\s.*?;`).FindAllString(schema, -1) {
		if strings.Contains(change, "CHECK ("+column+" IN") {
			body = change
		}
	}
	m := regexp.MustCompile(`(?s)CHECK \(` + column + ` IN\s*\((.*?)\)\)`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no enum for %s.%s", table, column)
	}
	for _, q := range regexp.MustCompile(`'(\w+)'`).FindAllStringSubmatch(m[1], -1) {
		out = append(out, q[1])
	}
	slices.Sort(out)
	return
}

func TestFeatureMapIsComplete(t *testing.T) {
	doc, err := os.ReadFile("../docs/feature-map.md")
	if err != nil {
		t.Fatal(err)
	}
	api, agent := load(t, API), load(t, Agent)
	var tables []string
	for _, m := range regexp.MustCompile(`CREATE TABLE (\w+) \(`).FindAllStringSubmatch(schema, -1) {
		tables = append(tables, m[1])
	}
	known := map[int][]string{2: operations(api), 3: append(operations(agent), enum(agent, "Operation", "action")...), 4: tables}
	used, features := map[int]map[string]bool{2: {}, 3: {}, 4: {}}, 0
	name := regexp.MustCompile("`(\\w+)`")
	for _, line := range strings.Split(string(doc), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) != 6 || strings.Contains(cells[1], "---") || strings.TrimSpace(cells[1]) == "Feature" {
			continue
		}
		features++
		for col, names := range known {
			found := name.FindAllStringSubmatch(cells[col], -1)
			if len(found) == 0 && !(col == 3 && strings.Contains(cells[col], "None needed")) {
				t.Errorf("%s: column %d is empty", cells[1], col)
			}
			for _, f := range found {
				if !slices.Contains(names, f[1]) {
					t.Errorf("%s: %s does not exist", cells[1], f[1])
				}
				used[col][f[1]] = true
			}
		}
	}
	if features != 54 {
		t.Errorf("found %d features, want 54", features)
	}
	for col, names := range known {
		for _, n := range names {
			if !used[col][n] {
				t.Errorf("%s is not in the feature map", n)
			}
		}
	}
}

// The same list of values appears in up to three files. They must agree.
func TestSharedValuesAgree(t *testing.T) {
	api, agent := load(t, API), load(t, Agent)
	for _, c := range []struct {
		what string
		a, b []string
	}{
		{"job types", enum(api, "JobType"), sqlEnum(t, "jobs", "type")},
		{"agent actions", enum(api, "JobType"), enum(agent, "Operation", "action")},
		{"job states", enum(api, "JobState"), sqlEnum(t, "jobs", "state")},
		{"batch kinds", enum(api, "Batch", "kind"), sqlEnum(t, "job_batches", "kind")},
		{"batch states", enum(api, "Batch", "state"), sqlEnum(t, "job_batches", "state")},
		{"instance states", enum(api, "InstanceState"), sqlEnum(t, "instances", "observed_state")},
		{"exposure", enum(api, "Exposure"), sqlEnum(t, "instances", "exposure")},
		{"volume states", enum(api, "VolumeState"), sqlEnum(t, "volumes", "state")},
		{"import states", enum(api, "Import", "state"), sqlEnum(t, "imports", "state")},
		{"roles", enum(api, "Role"), sqlEnum(t, "users", "role")},
		{"roles on a server", enum(api, "ServerRole"), sqlEnum(t, "server_access", "role")},
		{"host states", enum(api, "Host", "status"), sqlEnum(t, "hosts", "status")},
		{"network modes", enum(api, "NetworkMode"), sqlEnum(t, "hosts", "network_mode")},
		{"host checks", enum(api, "HostCheck", "name"), enum(agent, "HostCheck", "name")},
		{"import content", enum(api, "Import", "content"), sqlEnum(t, "imports", "content")},
		{"import sources", enum(api, "Import", "source"), sqlEnum(t, "imports", "source")},
		{"software", enum(api, "Software"), enum(agent, "InstanceSpec", "software")},
		{"plugin sources", enum(api, "PluginSourceName"), sqlEnum(t, "plugin_sources", "source")},
		{"plugin origins", enum(api, "PluginOrigin"), sqlEnum(t, "volume_plugins", "source")},
		{"log sources", enum(api, "LogSet", "source"), sqlEnum(t, "log_sets", "source")},
		{"log gaps", enum(api, "LogGap", "reason"), enum(agent, "LogGap", "reason")},
		{"settings states", enum(api, "SettingsRevision", "state"), sqlEnum(t, "settings_revisions", "state")},
		{"player actions", enum(api, "PlayerChange", "action"), enum(agent, "PlayerChange", "action")},
		{"schedule actions", enum(api, "ScheduleAction"), sqlEnum(t, "schedules", "action")},
		{"backup states", enum(api, "Backup", "state"), sqlEnum(t, "backups", "state")},
		{"backup copy states", enum(api, "BackupCopy", "state"), sqlEnum(t, "backups", "copy_state")},
		{"storage providers", enum(api, "BackupStorageProvider"), sqlEnum(t, "backup_storage", "provider")},
		{"backup origins", enum(api, "Backup", "origin"), sqlEnum(t, "backups", "origin")},
		{"alert kinds", enum(api, "Alert", "kind"), sqlEnum(t, "alerts", "kind")},
		{"alert channel types", enum(api, "AlertChannel", "type"), sqlEnum(t, "alert_channels", "type")},
		{"port binding", enum(agent, "InstanceSpec", "network", "bind"), sqlEnum(t, "instance_ports", "bind")},
	} {
		if !slices.Equal(c.a, c.b) {
			t.Errorf("%s differ: %v and %v", c.what, c.a, c.b)
		}
	}
	props := func(d *openapi3.T, s string) (out map[string]any) {
		out = map[string]any{}
		for k, v := range d.Components.Schemas[s].Value.Properties {
			v.Value.Description = ""
			b, _ := json.Marshal(v.Value)
			out[k] = string(b)
		}
		return
	}
	if a, b := props(api, "InstanceSettings"), props(agent, "Settings"); !reflect.DeepEqual(a, b) {
		t.Errorf("settings differ: %v and %v", a, b)
	}
}

func TestEveryOperationHasOwnerAndRole(t *testing.T) {
	for _, d := range []*openapi3.T{load(t, API), load(t, Agent)} {
		for path, p := range d.Paths.Map() {
			for method, o := range p.Operations() {
				if o.Extensions["x-module"] == nil || strings.HasPrefix(d.Info.Title, "CraftMatrix control") && o.Extensions["x-min-role"] == nil {
					t.Errorf("%s %s has no module or role", method, path)
				}
			}
		}
	}
}

// Somebody has to decide for each operation on a server whether a role on only
// that server is enough. Use `none` if it also touches other servers or the
// host. See the top of the contract.
func TestOperationsOnServersSayWhoMayUseThem(t *testing.T) {
	for path, p := range load(t, API).Paths.Map() {
		if !strings.HasPrefix(path, "/instances/{id}") {
			continue
		}
		for method, o := range p.Operations() {
			if a := o.Extensions["x-server-access"]; a != "instance" && a != "none" {
				t.Errorf("%s %s needs x-server-access: instance or none", method, path)
			}
		}
	}
}
