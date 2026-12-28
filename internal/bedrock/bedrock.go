// Package bedrock holds what the control plane and the agent both have to know
// about Bedrock servers.
package bedrock

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The values that an entry of server.properties can have.
var (
	yesNo  = []string{"true", "false"}
	number = []string{}
)

// properties are the entries of server.properties that people can change
// freely. The image ignores names that it does not know, and the server
// ignores wrong values, so both are checked.
var properties = map[string][]string{
	"force-gamemode":                                        yesNo,
	"allow-cheats":                                          yesNo,
	"tick-distance":                                         number,
	"player-idle-timeout":                                   number,
	"max-threads":                                           number,
	"level-type":                                            {"DEFAULT", "FLAT", "LEGACY"},
	"default-player-permission-level":                       {"visitor", "member", "operator"},
	"texturepack-required":                                  yesNo,
	"content-log-file-enabled":                              yesNo,
	"content-log-level":                                     {"verbose", "info", "warning", "error"},
	"content-log-console-output-enabled":                    yesNo,
	"compression-threshold":                                 number,
	"compression-algorithm":                                 {"zlib", "snappy"},
	"server-authoritative-movement":                         {"server-auth", "client-auth", "server-auth-with-rewind"},
	"player-position-acceptance-threshold":                  number,
	"player-movement-score-threshold":                       number,
	"player-movement-distance-threshold":                    number,
	"player-movement-duration-threshold-in-ms":              number,
	"player-movement-action-direction-threshold":            number,
	"correct-player-movement":                               yesNo,
	"server-authoritative-block-breaking":                   yesNo,
	"server-authoritative-block-breaking-pick-range-scalar": number,
	"chat-restriction":                                      {"None", "Dropped", "Disabled"},
	"disable-player-interaction":                            yesNo,
	"client-side-chunk-generation-enabled":                  yesNo,
	"block-network-ids-are-hashes":                          yesNo,
	"disable-persona":                                       yesNo,
	"disable-custom-skins":                                  yesNo,
	"server-build-radius-ratio":                             nil, // "Disabled" or a number
	"script-watchdog-enable":                                yesNo,
	"script-watchdog-enable-exception-handling":             yesNo,
	"script-watchdog-enable-shutdown":                       yesNo,
	"script-watchdog-hang-exception":                        yesNo,
	"script-watchdog-hang-threshold":                        number,
	"script-watchdog-spike-threshold":                       number,
	"script-watchdog-slow-threshold":                        number,
	"script-watchdog-memory-warning":                        number,
	"script-watchdog-memory-limit":                          number,
	"op-permission-level":                                   number,
	"emit-server-telemetry":                                 yesNo,
	"msa-gamertags-only":                                    yesNo,
	"item-transaction-logging-enabled":                      yesNo,
}

// CheckProperty returns why an entry cannot be set, or an empty text.
func CheckProperty(name, value string) string {
	allowed, known := properties[name]
	switch {
	case !known:
		return fmt.Sprintf("%q is not a setting of Bedrock servers that can be changed here", name)
	case allowed == nil:
		if value != "Disabled" && !isNumber(value) {
			return fmt.Sprintf("%s has to be Disabled or a number", name)
		}
	case len(allowed) == 0:
		if !isNumber(value) {
			return fmt.Sprintf("%s has to be a number", name)
		}
	case !slices.Contains(allowed, value):
		return fmt.Sprintf("%s has to be one of %s", name, strings.Join(allowed, ", "))
	}
	return ""
}

func isNumber(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return err == nil && !strings.ContainsAny(s, "xXpPnN_")
}

// Variable is the name under which the image takes an entry.
func Variable(property string) string {
	return strings.ToUpper(strings.ReplaceAll(property, "-", "_"))
}

// MinViewDistance is the lowest view distance that the server accepts.
const MinViewDistance = 5

var version = regexp.MustCompile(`^[0-9]{1,4}(\.[0-9]{1,4}){2,3}$`)

// IsVersion accepts complete versions such as 1.26.71.1.
func IsVersion(s string) bool { return version.MatchString(s) }

// Download is where Mojang offers a version. Only the host fetches it, after
// somebody has accepted the EULA.
func Download(version string) string {
	return "https://www.minecraft.net/bedrockdedicatedserver/bin-linux/bedrock-server-" + version + ".zip"
}

var fromURL = regexp.MustCompile(`^https://www\.minecraft\.net/bedrockdedicatedserver/bin-linux/bedrock-server-([0-9.]+)\.zip$`)

// VersionOf is the version in such an address, or empty.
func VersionOf(url string) string {
	if m := fromURL.FindStringSubmatch(url); m != nil && IsVersion(m[1]) {
		return m[1]
	}
	return ""
}

// gamertag has letters of any alphabet, digits and spaces.
var gamertag = regexp.MustCompile(`^[\p{L}\p{N}\p{M}_#-]([\p{L}\p{N}\p{M}_# -]{0,18}[\p{L}\p{N}\p{M}_#-])?$`)

// IsGamertag reports whether a name can be the one of a Bedrock player.
func IsGamertag(s string) bool { return gamertag.MatchString(s) }
