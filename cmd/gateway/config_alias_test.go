package main

import "testing"

func TestGatewayEnvironmentAliases(t *testing.T) {
	values := map[string]string{}
	lookup := func(key string) (string, bool) { v, ok := values[key]; return v, ok }
	name := "REINOR_JOIN_DB"
	legacy := "RINOMESH_JOIN_DB"
	values[legacy] = "old"
	if got, err := resolveGatewayEnv(name, lookup); err != nil || got != "old" {
		t.Fatal("legacy value not retained")
	}
	values[name] = "new"
	if _, err := resolveGatewayEnv(name, lookup); err == nil {
		t.Fatal("conflicting paths accepted")
	}
	values[legacy] = "new"
	if got, err := resolveGatewayEnv(name, lookup); err != nil || got != "new" {
		t.Fatal("matching configuration rejected")
	}
	delete(values, legacy)
	if got, err := resolveGatewayEnv(name, lookup); err != nil || got != "new" {
		t.Fatal("canonical configuration not used")
	}
}
