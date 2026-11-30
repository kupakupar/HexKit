package main

import (
	"encoding/json"
	"math/rand"
	"os"
	"testing"
)

// TestAugEvalDump 导出「推理选的卡 / 数据选的卡」, 交给离线脚本用独立来源的对局检验谁选得好。
// HEXKIT_AUGEVAL=<输出.json> go test -run TestAugEvalDump .
func TestAugEvalDump(t *testing.T) {
	out := os.Getenv("HEXKIT_AUGEVAL")
	if out == "" {
		t.Skip("设 HEXKIT_AUGEVAL=<输出文件>")
	}
	setDB(recoLoadDB())
	db := curDB()
	session.setForTest(func(s *sessionState) { s.variant = map[int]string{} })
	comps := [][]int{nil, {32, 54, 89, 16, 412}}
	type row struct {
		Champ int       `json:"champ"`
		IDs   []string  `json:"ids"`
		Est   []float64 `json:"est"`
		Think int       `json:"think"`
		Data  int       `json:"data"`
		Comp  int       `json:"comp"`
		Score []int     `json:"score"`
		Excl  []bool    `json:"excl"`
		Cover bool      `json:"cover"`
		Confl string    `json:"confl"`
		Marks [][]int   `json:"marks"`
	}
	var rows []row
	rnd := rand.New(rand.NewSource(7))
	for _, c := range db.Champions {
		session.setForTest(func(s *sessionState) {
			s.myChamp, s.gameMode, s.augPicked = c.ID, "KIWI", nil
		})
		ctx := augContextNow(c.ID)
		for _, rar := range []string{"prismatic", "gold", "silver"} {
			var ids []string
			for id := range c.AWR {
				if a := db.Augments[id]; a != nil && a.Rarity == rar {
					ids = append(ids, id)
				}
			}
			sortStrings(ids)
			if len(ids) < 3 {
				continue
			}
			for k := 0; k < 40; k++ {
				p := rnd.Perm(len(ids))[:3]
				var cs []augChoice
				for _, j := range p {
					cs = append(cs, augChoiceOf(ids[j], c.ID))
				}
				markBest(cs)
				data := -1
				for i := range cs {
					if cs[i].Best {
						data = i
					}
				}
				for ci, comp := range comps {
					th := augThink(cs, ctx, nil, comp)
					r := row{Champ: c.ID, Think: th.Best, Data: data, Comp: ci, Score: th.Score, Excl: th.Excluded, Cover: th.Covered, Confl: th.Conflict}
					for _, st := range th.Steps {
						r.Marks = append(r.Marks, st.Marks)
					}
					for _, x := range cs {
						r.IDs = append(r.IDs, x.ID)
						r.Est = append(r.Est, x.Est)
					}
					rows = append(rows, r)
				}
			}
		}
	}
	b, _ := json.Marshal(rows)
	if err := os.WriteFile(out, b, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("导出 %d 组", len(rows))
}
