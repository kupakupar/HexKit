package main

import "testing"

func TestDBBehindGameCrossSeason(t *testing.T) {
	origDB := curDB()
	origGame := gamePatch.Load()
	defer func() {
		setDB(origDB)
		if origGame != nil {
			gamePatch.Store(origGame)
		} else {
			gamePatch.Store("")
		}
	}()

	cases := []struct {
		name      string
		dbDDragon string
		game      string
		wantGap   int
	}{
		{"同版本", "16.24.1", "16.24", 0},
		{"库超前", "16.24.1", "16.23", 0},
		{"同赛季小版本落后1", "16.24.1", "16.25", 1},
		{"同赛季小版本落后2", "16.24.1", "16.26", 2},
		{"常规新赛季16→17", "16.24.1", "17.1", 1},
		{"年份化新赛季16→26", "16.24.1", "26.25", 1},
		{"年份化新赛季16→27", "16.24.1", "27.1", 1},
		{"年份化常规换年26→27", "26.24.1", "27.1", 1},
		{"格式异常大跳不误报16→20", "16.24.1", "20.1", 0},
		{"格式异常大跳不误报16→99", "16.24.1", "99.1", 0},
	}
	for _, tc := range cases {
		setDB(&recoDB{DDragon: tc.dbDDragon})
		gamePatch.Store(tc.game)
		gap, dp, gp := dbBehindGame()
		if gap != tc.wantGap {
			t.Errorf("%s: dbBehindGame(%s, %s) = (%d, %s, %s), want %d", tc.name, tc.dbDDragon, tc.game, gap, dp, gp, tc.wantGap)
		}
	}
}
