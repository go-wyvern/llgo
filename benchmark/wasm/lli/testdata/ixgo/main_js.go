package main

import "syscall/js"

func main() {
	load(js.Global().Get("ixgoSource").String())
	js.Global().Set("ixgoReady", true)
	select {}
}
