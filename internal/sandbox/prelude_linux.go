//go:build linux

// prelude_linux.go: встраивает Python-прелюд с обёрткой target_read в бинарник песочницы.
package sandbox

import _ "embed"

//go:embed prelude.py
var pythonPrelude string
