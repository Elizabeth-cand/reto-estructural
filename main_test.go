package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTiming(t *testing.T) {
	b, _ := content.ReadFile("preguntas.json")
	json.Unmarshal(b, &qs)
	r := &Room{Host: "host", Start: time.Now(), Players: []Player{{"A", "a", 0}, {"B", "b", 0}}, Answers: map[[2]int]Answer{}}
	for j, q := range qs {
		r.Answers[[2]int{j, 0}] = Answer{q.A, 1000}
	}
	for _, c := range []struct {
		s int
		p string
	}{{0, "answer"}, {34, "answer"}, {35, "review"}, {45, "answer"}, {359, "review"}, {360, "finished"}} {
		s := state(r, "a", r.Start.Add(time.Duration(c.s)*time.Second))
		if s["phase"] != c.p {
			t.Fatalf("%d: %v", c.s, s)
		}
		if c.s == 360 && s["teams"].([]Team)[0].Score != 12 {
			t.Fatal(s)
		}
	}
}
