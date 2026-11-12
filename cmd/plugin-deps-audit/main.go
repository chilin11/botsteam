package main

import (
	"botsteam/internal/officialplugins/depsaudit"
	"botsteam/internal/pluginkit"
)

func main() { pluginkit.Main(depsaudit.Tools()) }
