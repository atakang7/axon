// Command axon-chrome is the bridge to your Chrome. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/acp/piece"
	"github.com/atakang7/axon/tools/chrome"
)

func main() { piece.Main(piece.Chrome, chrome.Run) }
