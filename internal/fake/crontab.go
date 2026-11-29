package fake

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	crontabChars = regexp.MustCompile(`^[\w*,/ -]+$`)
	digits       = regexp.MustCompile(`^\d+$`)
)

type cronField struct {
	name     string
	min, max int
	names    []string
}

var cronFields = []cronField{
	{"minute", 0, 59, nil},
	{"hour", 0, 23, nil},
	{"day of month", 1, 31, nil},
	{"month", 1, 12, []string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}},
	{"day of week", 0, 7, []string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}},
}

// crontabProblem ports the API's crontab schema and core's parseCrontab; "never matches" stays with the real server.
func crontabProblem(expression string) string {
	switch {
	case expression == "" || len(expression) > 100:
		return "must be 1 to 100 characters"
	case !crontabChars.MatchString(expression):
		return "may hold only digits, names, *, comma, /, - and spaces"
	case strings.TrimSpace(expression) != expression:
		return "must not start or end with whitespace"
	}
	texts := strings.Fields(expression)
	if len(texts) != 5 {
		return "a crontab has exactly 5 fields: minute hour day-of-month month day-of-week"
	}
	for i, field := range cronFields {
		if problem := field.problem(texts[i]); problem != "" {
			return problem
		}
	}
	return ""
}

func (f cronField) value(text string) (int, string) {
	var value int
	if digits.MatchString(text) {
		var err error
		if value, err = strconv.Atoi(text); err != nil {
			return 0, fmt.Sprintf("%s %s is outside %d-%d", f.name, text, f.min, f.max)
		}
	} else {
		index := slices.Index(f.names, strings.ToUpper(text))
		if index < 0 {
			return 0, fmt.Sprintf("invalid %s %q", f.name, text)
		}
		value = index
		if f.name == "month" {
			value++
		}
	}
	if value < f.min || value > f.max {
		return 0, fmt.Sprintf("%s %d is outside %d-%d", f.name, value, f.min, f.max)
	}
	return value, ""
}

func (f cronField) problem(text string) string {
	for _, part := range strings.Split(text, ",") {
		base, step, hasStep := strings.Cut(part, "/")
		if hasStep && (strings.Contains(step, "/") || !digits.MatchString(step) || strings.Trim(step, "0") == "") {
			return fmt.Sprintf("invalid step in %q", part)
		}
		if base == "*" {
			continue
		}
		if !strings.Contains(base, "-") {
			if _, problem := f.value(base); problem != "" {
				return problem
			}
			continue
		}
		bounds := strings.Split(base, "-")
		if len(bounds) != 2 {
			return fmt.Sprintf("invalid %s %q", f.name, base)
		}
		start, problem := f.value(bounds[0])
		if problem != "" {
			return problem
		}
		end, problem := f.value(bounds[1])
		if problem != "" {
			return problem
		}
		if start > end {
			return fmt.Sprintf("range %q runs backwards", base)
		}
	}
	return ""
}
