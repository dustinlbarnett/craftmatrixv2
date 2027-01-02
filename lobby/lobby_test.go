package lobby

import (
	"testing"

	"craftmatrix/lobby/jartest"
)

func TestJarIsUpToDate(t *testing.T) { jartest.UpToDate(t, Jar, Version) }
