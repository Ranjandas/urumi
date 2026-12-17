package main

import "github.com/Ranjandas/urumi/pkg/driver/plugin"

func main() {
	plugin.Serve(NewMinikubeDriver())
}
