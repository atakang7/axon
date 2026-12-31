# 01 The runtime doesn't know OpenRouter

## Why

Everything OpenRouter offers is worth having, and Axon shows nearly all of it as
buttons. That is exactly the problem: OpenRouter adds things all the time, and
today each new one means opening the heart of Axon.

We saw its switches named inside the runtime: web search, price sorting, private
providers, free models first, cost routing. The request builder asks "is this
OpenRouter?" while it works. The plug in `plug/openrouter` says at its top that
the core never depends on it, and the core imports it.

A plug should bring its own buttons. The runtime needs four things from a model:
send this, stream the answer, say what it cost, say what went wrong. The rest
belongs to the plug, and the runtime hands those settings over without reading
them.

This piece is first because it is the clearest case of the whole idea. If this
socket is right, the others copy its shape.

## What we turned down

- **A common interface for all providers.** It would only hold what every provider
  shares, and we'd lose the reasons we use OpenRouter.
- **Listing the known buttons in the runtime as "options".** It is the same
  knowledge in a different place.

## True when it's done

- The runtime contains no OpenRouter name, address, field or import, and the
  boundary test in `runtime/boundaries_test.go` keeps it that way.
- The plug tells the windows which buttons it has. No window keeps its own list.
- Every button that works today still works and sends OpenRouter the same request.

## Prove it

Add a made-up button to the plug only. It appears in the window, its value reaches
the request, and no file in the runtime changed. Then remove it.

Also record the requests Axon sends today, one per button, and compare them with
the ones it sends afterwards.

## Leave alone

How the loop thinks, how retries behave, and what the windows show.

## Learned

`ModelPlug` (`runtime/model_plug.go`) carries opaque `ModelConfig.Options` (`yaml:",inline"`), `Routing map[string]any`, and `ModelControl` descriptors so later plugs (sessions, memory, traces) can follow the same socket shape without leaking product keys into `runtime/`.
