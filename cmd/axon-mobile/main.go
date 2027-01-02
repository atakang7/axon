// Command axon-mobile serves Axon Mobile, the page for your phone. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/mobile"
)

func main() { piece.Main(piece.Mobile, mobile.Main) }
