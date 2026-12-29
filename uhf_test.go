package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
)

// fakeAntenna imita o subconjunto da Access API usado pelo sistema (não substitui o teste real).
type fakeAntenna struct {
	mu      sync.Mutex
	objects map[string][]map[string]any
	next    int
	log     []string
	*httptest.Server
}

func newFakeAntenna() *fakeAntenna {
	f := &fakeAntenna{objects: map[string][]map[string]any{"portals": {{"id": 1.0}}, "time_zones": {{"id": 1.0}}}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var in struct {
			Object string
			Values json.RawMessage
			Where  map[string]map[string]any
			Order  []string
		}
		json.NewDecoder(r.Body).Decode(&in)
		match := func(o map[string]any) bool {
			for k, v := range in.Where[in.Object] {
				if op, ok := v.(map[string]any); ok {
					if num(o[k]) <= num(op[">"]) {
						return false
					}
				} else if fmt.Sprint(o[k]) != fmt.Sprint(v) || o[k] == nil {
					return false
				}
			}
			return true
		}
		f.log = append(f.log, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".fcgi")+" "+in.Object)
		switch strings.TrimPrefix(r.URL.Path, "/") {
		case "system_information.fcgi":
			w.Write([]byte(`{"time":100000}`))
		case "login.fcgi":
			w.Write([]byte(`{"session":"s"}`))
		case "create_objects.fcgi":
			var values []map[string]any
			json.Unmarshal(in.Values, &values)
			for _, v := range values {
				if v["id"] == nil {
					f.next++
					v["id"] = float64(1000 + f.next)
				}
				f.objects[in.Object] = append(f.objects[in.Object], v)
			}
			w.Write([]byte(`{}`))
		case "modify_objects.fcgi":
			id := in.Where[in.Object]["id"]
			for _, o := range f.objects[in.Object] {
				if o["id"] == id {
					var values map[string]any
					json.Unmarshal(in.Values, &values)
					for k, v := range values {
						o[k] = v
					}
				}
			}
		case "destroy_objects.fcgi":
			kept := []map[string]any{}
			for _, o := range f.objects[in.Object] {
				if !match(o) {
					kept = append(kept, o)
				}
			}
			f.objects[in.Object] = kept
			w.Write([]byte(`{}`))
		case "load_objects.fcgi":
			out := []map[string]any{}
			for _, o := range f.objects[in.Object] {
				if match(o) {
					out = append(out, o)
				}
			}
			if len(in.Order) > 1 && len(out) > 0 {
				out = out[len(out)-1:]
			}
			json.NewEncoder(w).Encode(map[string]any{in.Object: out})
		}
	}))
	return f
}

func (f *fakeAntenna) called(what string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.log, what)
}

func (f *fakeAntenna) count(object string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects[object])
}

func (f *fakeAntenna) add(object string, v map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[object] = append(f.objects[object], v)
}
