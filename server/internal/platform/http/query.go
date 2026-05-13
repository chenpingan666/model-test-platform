package http

import (
	"net/http"
	"strconv"
	"strings"
)

const (
	defaultLimit = 50
	maxLimit     = 500
)

func ParsePage(r *http.Request) Page {
	query := r.URL.Query()
	limit := parseInt(query.Get("limit"), defaultLimit)
	offset := parseInt(query.Get("offset"), 0)
	if limit < 1 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	if offset < 0 {
		offset = 0
	}
	return Page{Limit: limit, Offset: offset}
}

func ParseSort(r *http.Request, allowed map[string]bool, fallback string) Sort {
	raw := strings.TrimSpace(r.URL.Query().Get("sort"))
	if raw == "" {
		raw = fallback
	}
	sort := Sort{Field: raw}
	if strings.HasPrefix(raw, "-") {
		sort.Field = strings.TrimPrefix(raw, "-")
		sort.Desc = true
	}
	if !allowed[sort.Field] {
		sort.Field = fallback
		sort.Desc = false
	}
	return sort
}

func ParseFilters(r *http.Request, allowed map[string]bool) []Filter {
	values := r.URL.Query()["filter"]
	filters := make([]Filter, 0, len(values))
	for _, raw := range values {
		parts := strings.SplitN(raw, ":", 3)
		if len(parts) != 3 {
			continue
		}
		field := strings.TrimSpace(parts[0])
		if !allowed[field] {
			continue
		}
		filters = append(filters, Filter{
			Field: field,
			Op:    strings.TrimSpace(parts[1]),
			Value: strings.TrimSpace(parts[2]),
		})
	}
	return filters
}

func parseInt(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

func boundedIntQuery(r *http.Request, key string, fallback int, minValue int, maxValue int) int {
	value := parseInt(strings.TrimSpace(r.URL.Query().Get(key)), fallback)
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}
