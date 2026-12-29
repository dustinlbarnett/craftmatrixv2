package mocklog

// Friends stands in for MCXboxBroadcast. Someone signs in once the code was
// shown: one time at first, and a second time after a renewal, whose answer
// has it too.
type Friends struct{ shown int }

func (f *Friends) Renew() { f.shown = -1 }

// View is a FriendAccount for a server with these settings.
func (f *Friends) View(settings map[string]any, state any) map[string]any {
	out := map[string]any{"state": "signed_in", "code": nil, "account": nil, "problem": nil, "message": nil}
	switch {
	case settings["friend_visible"] != true:
		f.shown = 0
		out["state"] = "off"
	case state != "running":
		out["state"] = "stopped"
	case f.shown < 1:
		f.shown++
		out["state"], out["code"] = "code", "ABCD1234"
	default:
		out["account"] = "Lobby Bot"
	}
	return out
}
