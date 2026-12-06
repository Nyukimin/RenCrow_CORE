package task

import "testing"

func TestTaskMeetingAudienceSHA256AcceptsFixedBookClubRoster(t *testing.T) {
	audience := []string{"mio", "shiro", "kuro", "midori"}
	if _, err := TaskMeetingAudienceSHA256(audience); err != nil {
		t.Fatalf("TaskMeetingAudienceSHA256(%v) error = %v, want fixed book club roster accepted", audience, err)
	}
	shiroFacilitated := []string{"shiro", "mio", "kuro", "midori"}
	if _, err := TaskMeetingAudienceSHA256(shiroFacilitated); err != nil {
		t.Fatalf("TaskMeetingAudienceSHA256(%v) error = %v, want same fixed roster accepted", shiroFacilitated, err)
	}
	if TaskMeetingRosterForAudience(shiroFacilitated) != TaskMeetingRosterBookClub4 {
		t.Fatalf("TaskMeetingRosterForAudience(%v) did not recognize the fixed book roster", shiroFacilitated)
	}
}

func TestTaskMeetingAudienceSHA256RejectsOtherFourActorSets(t *testing.T) {
	for _, audience := range [][]string{
		{"mio", "shiro", "kuro"},
		{"mio", "shiro", "aka", "ao"},
		{"mio", "shiro", "kuro", "mio"},
	} {
		if _, err := TaskMeetingAudienceSHA256(audience); err == nil {
			t.Errorf("TaskMeetingAudienceSHA256(%v) succeeded, want unsupported roster rejected", audience)
		}
	}
}

func TestTaskMeetingBookDiscussionRequiresFacilitatorFirstAndAllRosterMembers(t *testing.T) {
	discussion := TaskMeetingBookDiscussion{
		BookTitle: "注文の多い料理店", BoardThreadID: "t_09b0a0b54a10ac8d70f88a04",
		BoardChannelID: "slack_c0c6j86evsr", FacilitatorID: "shiro",
	}
	validOrder := TaskMeetingBookClubAudienceFor("shiro")
	if err := discussion.Validate(validOrder); err != nil {
		t.Fatalf("Validate(%v) error = %v, want facilitator member accepted", validOrder, err)
	}
	for _, audience := range [][]string{
		{"mio", "shiro", "kuro", "midori"},
		{"shiro", "mio", "aka", "midori"},
		{"shiro", "mio", "kuro"},
	} {
		if err := discussion.Validate(audience); err == nil {
			t.Errorf("Validate(%v) succeeded, want invalid facilitator-first roster rejected", audience)
		}
	}
}
