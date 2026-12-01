package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed index.html preguntas.json assets/*
var content embed.FS

const round = 45
const answer = 35
const total = 360

var names = []string{"Equipo Amarillo · Estructuras", "Equipo Azul · Materiales", "Equipo Morado · Puentes", "Equipo Rosa · Topografía", "Equipo Verde · Planificación"}

type Q struct {
	Nivel  string   `json:"nivel"`
	Tema   string   `json:"tema"`
	P      int      `json:"p"`
	Q      string   `json:"q"`
	O      []string `json:"o"`
	A      int      `json:"a"`
	E      string   `json:"e"`
	Fuente string   `json:"fuente"`
	Img    string   `json:"img"`
}

var qs []Q

type Player struct {
	Name, Key string
	Team      int
}
type Answer struct {
	Choice int
	Ms     int
}
type Room struct {
	Code, Host string
	Players    []Player
	Start      time.Time
	Created    time.Time
	Answers    map[[2]int]Answer
}
type Team struct {
	ID      int      `json:"id"`
	Name    string   `json:"name"`
	Members []string `json:"members"`
	Score   int      `json:"score"`
	Speed   int      `json:"speed"`
	Hits    int      `json:"hits"`
}

var rooms = map[string]*Room{}
var mu sync.Mutex

func token() string {
	b := make([]byte, 24)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func code() string {
	const chars = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 5)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b)
}
func state(r *Room, key string, now time.Time) map[string]any {
	elapsed := 0.
	phase := "lobby"
	if !r.Start.IsZero() {
		elapsed = math.Max(0, now.Sub(r.Start).Seconds())
		phase = "answer"
		if elapsed >= total {
			phase = "finished"
		} else if math.Mod(elapsed, round) >= answer {
			phase = "review"
		}
	}
	idx := min(len(qs)-1, int(elapsed/round))
	visible := idx
	if phase == "review" || phase == "finished" {
		visible++
	}
	if phase == "lobby" {
		visible = 0
	}
	team := -1
	role := "watch"
	if key == r.Host {
		role = "host"
	}
	for _, p := range r.Players {
		if p.Key == key {
			team = p.Team
			role = "player"
		}
	}
	scores := []Team{}
	for t := 0; t < (len(r.Players)+1)/2; t++ {
		s := Team{ID: t, Name: names[t], Members: []string{}}
		for _, p := range r.Players {
			if p.Team == t {
				s.Members = append(s.Members, p.Name)
			}
		}
		for j := 0; j < visible; j++ {
			if a, ok := r.Answers[[2]int{j, t}]; ok && a.Choice == qs[j].A {
				s.Score += qs[j].P
				s.Speed += a.Ms
				s.Hits++
			}
		}
		scores = append(scores, s)
	}
	sort.Slice(scores, func(i, j int) bool {
		a, b := scores[i], scores[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Speed != b.Speed {
			return a.Speed < b.Speed
		}
		return a.ID < b.ID
	})
	winners := []int{}
	if phase == "finished" && len(scores) > 0 {
		for _, s := range scores {
			if s.Score == scores[0].Score && s.Speed == scores[0].Speed {
				winners = append(winners, s.ID)
			}
		}
	}
	var submitted any
	if a, ok := r.Answers[[2]int{idx, team}]; ok {
		submitted = a.Choice
	}
	var question any
	if phase != "lobby" {
		q := qs[idx]
		o := q.O
		if role != "player" && phase == "answer" {
			o = []string{}
		}
		m := map[string]any{"nivel": q.Nivel, "tema": q.Tema, "p": q.P, "q": q.Q, "o": o, "img": q.Img}
		if phase == "review" || phase == "finished" {
			m["a"] = q.A
			m["e"] = q.E
			m["fuente"] = q.Fuente
		}
		question = m
	}
	var teamValue any
	if team >= 0 {
		teamValue = team
	}
	rem := round - math.Mod(elapsed, round)
	if phase == "finished" {
		rem = 0
	}
	aRem := 0
	if phase == "answer" {
		aRem = int(math.Ceil(rem - (round - answer)))
	}
	return map[string]any{"code": r.Code, "role": role, "team": teamValue, "phase": phase, "round": idx + 1, "total": len(qs), "seconds": max(0, int(math.Ceil(total-elapsed))), "roundSeconds": int(math.Ceil(rem)), "answerSeconds": aRem, "teams": scores, "question": question, "submitted": submitted, "players": len(r.Players), "winners": winners}
}
func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func errReply(w http.ResponseWriter, msg string) { reply(w, 400, map[string]string{"error": msg}) }

type Input struct {
	Code, Key, Name string
	Round           int
	Choice          *int
}

func api(w http.ResponseWriter, req *http.Request) {
	mu.Lock()
	defer mu.Unlock()
	if req.Method == "GET" && req.URL.Path == "/api/state" {
		r := rooms[strings.ToUpper(req.URL.Query().Get("code"))]
		if r == nil {
			errReply(w, "Sala no encontrada.")
			return
		}
		reply(w, 200, state(r, req.URL.Query().Get("key"), time.Now()))
		return
	}
	if req.Method != "POST" {
		errReply(w, "Solicitud inválida.")
		return
	}
	var d Input
	req.Body = http.MaxBytesReader(w, req.Body, 4096)
	if json.NewDecoder(req.Body).Decode(&d) != nil {
		errReply(w, "Solicitud inválida.")
		return
	}
	if req.URL.Path == "/api/create" {
		now := time.Now()
		for c, r := range rooms {
			if now.Sub(r.Created) > 2*time.Hour {
				delete(rooms, c)
			}
		}
		if len(rooms) >= 200 {
			errReply(w, "Servidor ocupado. Intenta más tarde.")
			return
		}
		c := code()
		for rooms[c] != nil {
			c = code()
		}
		k := token()
		rooms[c] = &Room{Code: c, Host: k, Created: time.Now(), Answers: map[[2]int]Answer{}}
		reply(w, 200, map[string]string{"code": c, "key": k})
		return
	}
	r := rooms[strings.ToUpper(d.Code)]
	if r == nil {
		errReply(w, "Sala no encontrada.")
		return
	}
	switch req.URL.Path {
	case "/api/join":
		if !r.Start.IsZero() {
			errReply(w, "La carrera ya comenzó.")
			return
		}
		if len(r.Players) >= 10 {
			errReply(w, "La sala está llena (10 jugadores).")
			return
		}
		n := []rune(strings.TrimSpace(d.Name))
		if len(n) == 0 {
			errReply(w, "Escribe tu nombre o apodo.")
			return
		}
		if len(n) > 32 {
			n = n[:32]
		}
		k := token()
		r.Players = append(r.Players, Player{string(n), k, len(r.Players) / 2})
		reply(w, 200, map[string]string{"code": r.Code, "key": k})
	case "/api/start":
		if d.Key != r.Host {
			errReply(w, "Solo el anfitrión puede iniciar.")
			return
		}
		if !r.Start.IsZero() {
			errReply(w, "La carrera ya comenzó.")
			return
		}
		if len(r.Players) < 2 || len(r.Players)%2 != 0 {
			errReply(w, "Se necesitan parejas completas.")
			return
		}
		r.Start = time.Now()
		reply(w, 200, map[string]bool{"ok": true})
	case "/api/answer":
		team := -1
		for _, p := range r.Players {
			if p.Key == d.Key {
				team = p.Team
			}
		}
		if team < 0 {
			errReply(w, "Solo los jugadores pueden responder.")
			return
		}
		now := time.Now()
		s := state(r, d.Key, now)
		if s["phase"] != "answer" || s["round"] != d.Round {
			errReply(w, "El tiempo de esta pregunta terminó.")
			return
		}
		if d.Choice == nil || *d.Choice < 0 || *d.Choice >= 4 {
			errReply(w, "Opción inválida.")
			return
		}
		k := [2]int{d.Round - 1, team}
		if _, ok := r.Answers[k]; ok {
			errReply(w, "Tu pareja ya respondió.")
			return
		}
		r.Answers[k] = Answer{*d.Choice, int(now.Sub(r.Start).Milliseconds()) - round*1000*(d.Round-1)}
		reply(w, 200, map[string]bool{"ok": true})
	default:
		errReply(w, "Acción desconocida.")
	}
}
func main() {
	b, _ := content.ReadFile("preguntas.json")
	if err := json.Unmarshal(b, &qs); err != nil || len(qs)*round != total {
		log.Fatal("Banco inválido")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", api)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	files := http.FileServer(http.FS(content))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" || p == "index.html" {
			files.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(p, "assets/") {
			if f, e := fs.Stat(content, p); e == nil && !f.IsDir() {
				files.ServeHTTP(w, r)
				return
			}
		}
		http.NotFound(w, r)
	})
	port := os.Getenv("PORT")
	if port == "" {
		port = "8765"
	}
	ln, e := net.Listen("tcp", "0.0.0.0:"+port)
	if e != nil {
		log.Fatal("No se pudo iniciar el servidor: ", e)
	}
	fmt.Println("RETO ESTRUCTURAL - 6 MINUTOS\nDocente: http://localhost:8765\nEstudiantes: abre uno de estos enlaces desde la misma red Wi-Fi:")
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			ip, _, _ := net.ParseCIDR(a.String())
			if ip != nil && ip.To4() != nil && !ip.IsLinkLocalUnicast() {
				fmt.Printf("  http://%s:8765 (%s)\n", ip.String(), i.Name)
			}
		}
	}
	fmt.Println("Mantén esta ventana abierta. Ctrl+C para terminar.")
	if runtime.GOOS == "windows" && os.Getenv("PORT") == "" {
		exec.Command("rundll32", "url.dll,FileProtocolHandler", "http://localhost:8765").Start()
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second}
	log.Fatal(srv.Serve(ln))
}
