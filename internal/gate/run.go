package gate

import (
	"context"
	"errors"
)

func Run(args []string) error {
	if len(args) != 1 {
		return errors.New("invalid command")
	}
	switch args[0] {
	case "wait-for-gate-status":
		return WaitForGateStatus(context.Background())
	default:
		return errors.New("invalid command")
	}
}
