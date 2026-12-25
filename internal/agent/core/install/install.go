package install

import (
	"errors"
	"time"
)

const User = "craftmatrix"
const ShutdownTime = 5 * time.Minute

func Install([]string) error   { return errors.New("todo") }
func Uninstall([]string) error { return errors.New("todo") }
