package main

import (
	"os"
	"panemux/internal/hostagent"
)

var version = "dev"
var exitProcess = os.Exit

func main() {
	exitProcess(hostagent.RunCommand(version))
}
