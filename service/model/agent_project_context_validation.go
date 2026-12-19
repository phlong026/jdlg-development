package model

import "regexp"

var agentProjectPreferenceKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
