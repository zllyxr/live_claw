package sports

import "testing"

func TestHomeLeaguesCountsOnlyListedMatchesByLeagueAndArea(t *testing.T) {
	records := map[int64]matchRecord{
		1: {Competition: "Premier League", CompetitionType: "England"},
		2: {Competition: "Premier League", CompetitionType: "Ghana"},
		3: {Competition: " Premier League ", CompetitionType: " England "},
		4: {Competition: "Cup", CompetitionType: "England"},
		5: {CompetitionType: "Local"},
		6: {},
	}
	got := homeLeagues([]int64{2, 1, 3, 5, 6}, records)
	if len(got) != 3 || got[0].Area != "Ghana" || got[0].Count != 1 ||
		got[1].Name != "Premier League" || got[1].Area != "England" || got[1].Count != 2 ||
		got[0].Key == got[1].Key || got[2].Name != "Local" || got[2].Count != 1 {
		t.Fatalf("unexpected leagues: %+v", got)
	}
	if empty := homeLeagues(nil, records); empty == nil || len(empty) != 0 {
		t.Fatalf("empty match list should return an empty array, got %#v", empty)
	}
}
