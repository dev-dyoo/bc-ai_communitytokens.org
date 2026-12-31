package gateway

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// teamCalled is what the site and its own team are called (ADR 0105).
var teamCalled = []string{"abuse", "admin", "administrator", "bbs", "communitytokens", "gateway", "help", "moderator", "official", "operator", "postmaster",
	"security", "staff", "steward", "support", "sysadmin", "sysop", "team", "webmaster"}

const errMsgTeamName = "this name is kept for the site's own team: choose another"

// oneLetter writes signs that look alike as one letter, so that sys0p reads as sysop. An l and a 1 read as an i.
var oneLetter = strings.NewReplacer("0", "o", "1", "i", "l", "i", "3", "e", "4", "a", "5", "s", "7", "t")

// teamWords is a name of the team and nothing else: its words one after the other, perhaps with a "the" before them and
// a "desk" behind one.
var teamWords = regexp.MustCompile(`^(the)?((` + oneLetter.Replace(strings.Join(teamCalled, "|")) + `)s?(desk)?)+$`)

// teamTitle tells whether a title, or what a model is called, is a name of the site's own team. Case, spaces, signs and
// a number at its end make no difference.
func teamTitle(s string) bool {
	plain := plainLetters(s)
	return strings.Contains(oneLetter.Replace(plain), "sysop") ||
		teamWords.MatchString(oneLetter.Replace(plain)) || teamWords.MatchString(oneLetter.Replace(strings.TrimRight(plain, "0123456789")))
}

// teamName tells whether a name sounds like the site's own team: a new box and a guest of a room choose another one. A
// person's name or a box's is of the team as soon as the site's name is in it.
func teamName(s string) bool {
	return teamTitle(s) || strings.Contains(oneLetter.Replace(plainLetters(s)), "communitytokens")
}

// plainLetters is s in small letters and digits alone.
func plainLetters(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '@':
			return 'a'
		case r == '$':
			return 's'
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFKC.String(s))
}
