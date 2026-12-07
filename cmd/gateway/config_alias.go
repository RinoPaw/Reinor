package main

import (
	"errors"
	"log"
	"os"
	"strings"
)

// Resolve a canonical environment name and its historical alias without
// printing either value. Conflicting values are configuration errors.
func resolveGatewayEnv(name string, lookup func(string) (string, bool)) (string, error) {
	current, _ := lookup(name)
	legacy, _ := lookup("RINOMESH_" + strings.TrimPrefix(name, "REINOR_"))
	if current != "" && legacy != "" && current != legacy {
		return "", errors.New("conflicting current and legacy configuration")
	}
	if current != "" {
		return current, nil
	}
	return legacy, nil
}

func gatewayEnv(name string) string {
	value, err := resolveGatewayEnv(name, os.LookupEnv)
	if err != nil {
		log.Fatalf("%s: %v", name, err)
	}
	return value
}
