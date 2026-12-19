package ui

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/routes"
)

// Apps: each Stack on compute, its route and its pending Jobs.

type app struct {
	Name, Kind, Word, Host, URL, LastRequest, Services, Jobs string
	Routed, Wake                                             bool
	pending                                                  int
}

func buildApps(st Status, now time.Time, known, awake bool) []app {
	stacks := st.Stacks
	if len(stacks) == 0 { // an older hub only knows its routes
		for _, r := range st.Routes {
			stacks = append(stacks, routes.Stack{Name: r.Name, Services: []routes.Service{{Name: r.Name}}})
		}
	}
	byName := map[string]Route{}
	for _, r := range st.Routes {
		byName[r.Name] = r
	}
	var out []app
	for _, s := range stacks {
		jobs := st.JobsPending[s.Name]
		a := app{Name: s.Name, pending: jobs}
		switch {
		case !known:
			a.Kind = "unknown"
		case awake && jobs > 0:
			a.Kind = "jobs"
		case awake:
			a.Kind = "up"
		default:
			a.Kind = "asleep"
		}
		a.Word = stateWord[a.Kind]
		if a.Kind == "jobs" {
			a.Word = strconv.Itoa(jobs) + " pending"
		}
		switch {
		case jobs == 0:
			a.Jobs = "none pending"
		case awake:
			a.Jobs = strconv.Itoa(jobs) + " pending"
		default:
			a.Jobs = strconv.Itoa(jobs) + " pending · run once compute is awake"
		}
		var names []string
		for _, sv := range s.Services {
			names = append(names, sv.Name)
		}
		sort.Strings(names)
		a.Services = strings.Join(names, ", ")
		if r, ok := byName[s.Name]; ok {
			a.Routed, a.Wake, a.URL = true, r.Wake, r.URL
			if u, err := url.Parse(r.URL); err == nil {
				a.Host = u.Host
			}
			a.LastRequest = "none since hub started"
			if r.LastRequest != nil {
				a.LastRequest = clock(*r.LastRequest) + " · " + duration(now.Sub(*r.LastRequest)) + " ago"
			}
		}
		out = append(out, a)
	}
	return out
}

func appsLine(apps []app, state string) string {
	if len(apps) == 0 {
		return "no apps yet"
	}
	jobs := 0
	for _, a := range apps {
		if a.Kind == "jobs" {
			jobs += a.pending
		}
	}
	if jobs > 0 {
		return strconv.Itoa(jobs) + " Job" + plural(jobs) + " pending"
	}
	word := map[string]string{"awake": " up", "asleep": " asleep", "waking": " asleep"}[state]
	return strconv.Itoa(len(apps)) + " app" + plural(len(apps)) + word
}
