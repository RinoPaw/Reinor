// Package execution shares the provider budgets with the Gateway catalog.
package execution

import "time"

const (
	Dispatch    = 20 * time.Second
	Interaction = 18 * time.Second
	File        = 30 * time.Second
	ReplyGrace  = 5 * time.Second
	TaskDefault = 5 * time.Minute
	TaskMax     = time.Hour
	Campaign    = 30 * time.Minute
)
