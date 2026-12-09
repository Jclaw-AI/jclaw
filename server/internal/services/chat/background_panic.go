package chat

import (
	"log"
	"runtime/debug"
)

func logRecoveredPanic(task string) {
	if r := recover(); r != nil {
		log.Printf("[panic] %s recovered: %v\n%s", task, r, debug.Stack())
	}
}
