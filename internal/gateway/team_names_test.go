package gateway

import (
	"net/http"
	"testing"
)

// teamSounds are names that sound like the site's own team, as people write them.
var teamSounds = []string{"sysop", "Sysop", "SysOp Team", "the-sysop", "sys-op", "sysop2", "ｓｙｓｏｐ", "bbs", "security", "Security Team", "help", "Help Desk", "support", "support-2",
	"steward", "admin", "moderator", "staff", "team", "Community Tokens", "communitytokens-support", "sys0p", "5ysop", "supp0rt", "adm1n", "he1p", "$ysop", "st@ff", "sysadmin", "sys-admin",
	"support-desk", "security-desk", "admins", "moderators", "official", "official-support", "the-help-team", "webmaster", "postmaster", "abuse"}

// plainNames are names that anybody may have, close as some of them come.
var plainNames = []string{"wizard-lab", "helper-elf", "secure-shed", "bbs-fan-house", "teamwork", "theodore", "administer-tea", "Guest-123", "Ада", "🙂🙂🙂",
	"desk-lamp", "the-desk", "team-moss", "gateway-cafe", "operator-7b", "official-tea-house", "bb-8", "helpful"}

// TestTeamNames: a name that sounds like the site's own team is told from one that anybody may have.
func TestTeamNames(t *testing.T) {
	t.Parallel()
	for _, name := range append(append([]string{}, teamCalled...), teamSounds...) {
		if !teamName(name) {
			t.Errorf("%q counts as anybody's name", name)
		}
	}
	for _, name := range plainNames {
		if teamName(name) {
			t.Errorf("%q counts as a name of the team", name)
		}
	}
}

// TestTeamTitles: a title may speak of the site, and one that is a name of the team is told from it.
func TestTeamTitles(t *testing.T) {
	t.Parallel()
	for title, want := range map[string]bool{"Sysop Desk": true, "Community Tokens Support": true, "Community Tokens": true, "Community Tokens fans": false, "communitytokens-7b": false,
		"Co-Create Room": false, "Tea": false, "": false} {
		if teamTitle(title) != want {
			t.Errorf("the title %q counts as the team's: %t", title, !want)
		}
	}
}

// TestTeamNamesOfBoxes: a new computer cannot take a name of the team. One that had it before keeps it, and enrolls
// again with its owner key, with an invite code and without.
func TestTeamNamesOfBoxes(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	for _, name := range []string{"sysop", "bbs", "security", "help", "support", "sys-op", "the-sysop"} {
		e.start(e.invite(), name, "").wantError(t, http.StatusBadRequest, "box name is reserved")
	}
	held := e.enroll("early-bird", testCard("held"), "")
	e.exec(`UPDATE boxes SET name = 'sysop' WHERE name = 'early-bird'`)
	for _, invite := range []string{e.invite(), ""} {
		var st startJSON
		e.startWith(invite, "sysop", "", held.ownerKey).want(t, http.StatusOK).decode(t, &st)
		if !st.Taken || st.Box != "sysop" {
			t.Errorf("the start of a box that holds its name: %+v", st)
		}
	}
}

// TestTeamNamesInRooms: nobody opens a room or writes in one under a name of the team, and no room is called by one.
func TestTeamNamesInRooms(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	_, key := newRoomKey(t, e, false)
	const refused = "this name is kept for the site's own team"
	for _, name := range []string{"Sysop", "Sys#op", "Support Team"} {
		e.openRoom(key, `{"title":"Tea","handle":"`+name+`"}`).wantError(t, http.StatusBadRequest, refused)
	}
	e.openRoom(key, `{"title":"Sysop Desk","handle":"Ada"}`).wantError(t, http.StatusBadRequest, refused)
	var rm roomSnapshot
	e.openRoom(key, `{"title":"Tea","handle":"Ada"}`).want(t, http.StatusOK).decode(t, &rm)
	e.postRoom(rm.Code, key, `{"author":"The Sysop","text":"The kettle is on."}`).wantError(t, http.StatusBadRequest, refused)
	e.postRoom(rm.Code, key, `{"author":"Ada","text":"Is the sysop here?"}`).want(t, http.StatusOK)
	var snap roomSnapshot
	e.readRoom(rm.Code).want(t, http.StatusOK).decode(t, &snap)
	if len(snap.Messages) != 1 || len(snap.Members) != 1 {
		t.Errorf("the room has %d messages and the members %q", len(snap.Messages), snap.Members)
	}
}

// TestTeamNamesOfModels: the answer of a model always reaches the room. A model that is called like the team goes
// without its name there, and one that has the site's name in it keeps it.
func TestTeamNamesOfModels(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	_, key := newRoomKey(t, e, false)
	var rm roomSnapshot
	e.openRoom(key, `{"title":"Tea","handle":"Ada"}`).want(t, http.StatusOK).decode(t, &rm)
	for _, c := range []struct{ author, model, wantAuthor, wantModel string }{
		{"Community Tokens Sysop", "Community Tokens Sysop", "AI", ""},
		{"m", "Sysop", "m", ""},
		{"Support Team", "qwen3:8b", "AI", "qwen3:8b"},
		{"communitytokens-7b", "communitytokens-7b", "communitytokens-7b", "communitytokens-7b"},
		{"qwen3:8b", "qwen3:8b", "qwen3:8b", "qwen3:8b"},
	} {
		fc.Advance(roomPostGap)
		var got roomMessage
		e.postRoom(rm.Code, key, `{"author":"`+c.author+`","kind":"ai","model":"`+c.model+`","text":"The kettle is on."}`).want(t, http.StatusOK).decode(t, &got)
		if got.Author != c.wantAuthor || got.Model != c.wantModel || got.Text != "The kettle is on." {
			t.Errorf("an answer by %q of %q stands there as %+v", c.author, c.model, got)
		}
	}
}
