// Command axon-mobile serves Axon Mobile, the page for your phone. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/acp/piece"
	"github.com/atakang7/axon/apps/mobile"
)

func main() { piece.Main(piece.Mobile, mobile.Main) }
