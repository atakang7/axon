// Command axon-chrome is the bridge to your Chrome. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/tools/chrome"
)

func main() { piece.Main(piece.Chrome, chrome.Run) }
