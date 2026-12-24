//go:build !linux || !amd64

package hivm

import (
	"context"
	"errors"
)

func verifyPoolConfigPath(string) error {
	return errors.New("the isolated VM pool requires Linux on amd64")
}

func RunPool(context.Context, PoolConfig, PoolCommand) (any, error) {
	return nil, errors.New("the isolated VM pool requires Linux on amd64")
}
