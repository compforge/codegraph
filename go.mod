module github.com/compforge/codegraph

go 1.26.0

require (
	github.com/FlavioCFOliveira/GoGraph v0.17.3-0.20261123091815-186c4c48e5ea
	github.com/alitto/pond/v2 v2.7.1
	github.com/odvcencio/gotreesitter v1.0.0-rc.2.0.20261216004453-93d00007d68f
	m31labs.dev/canopy v0.19.1-0.20261215214114-9394f61ba93f
)

require (
	github.com/RoaringBitmap/roaring/v2 v2.26.0 // indirect
	github.com/antlr4-go/antlr/v4 v4.13.1 // indirect
	github.com/bits-and-blooms/bitset v1.25.0 // indirect
	github.com/mschoch/smat v0.2.0 // indirect
	golang.org/x/exp v0.0.0-20240506185415-9bf2ced13842 // indirect
	golang.org/x/sys v0.51.0 // indirect
)

// Temporary until odvcencio/canopy#45 lands. Remove both module overrides together.
replace m31labs.dev/canopy => github.com/qiankunli/canopy v0.19.1-0.20261216020123-277dacd61c69
