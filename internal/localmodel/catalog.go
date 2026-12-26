// SPDX-License-Identifier: MIT

package localmodel

// DefaultModel is the catalog entry used when no model is named.
const DefaultModel = "qwen3.5-4b"

// Model is one downloadable GGUF, pinned to a repo revision and checksum.
type Model struct {
	Name, Repo, Revision, File, SHA256, License string
	SizeBytes                                   int64
}

// Catalog returns the models `mote model pull` knows about.
func Catalog() []Model {
	return []Model{
		{Name: "qwen3.5-4b", Repo: "unsloth/Qwen3.5-4B-GGUF", Revision: "e87f176479d0855a907a41277aca2f8ee7a09523",
			File: "Qwen3.5-4B-Q4_K_M.gguf", SizeBytes: 2740937888, License: "Apache-2.0",
			SHA256: "00fe7986ff5f6b463e62455821146049db6f9313603938a70800d1fb69ef11a4"},
		{Name: "granite-4.1-3b", Repo: "unsloth/granite-4.1-3b-GGUF", Revision: "5b88826e4b80789548180f8faab39c5cf68772c9",
			File: "granite-4.1-3b-Q4_K_M.gguf", SizeBytes: 2099502400, License: "Apache-2.0",
			SHA256: "ac08a622126e1feec0e3ae6b08505c8ecdd90d9d4002f07ac8820fd6169eb979"},
		{Name: "qwen3.5-2b", Repo: "unsloth/Qwen3.5-2B-GGUF", Revision: "f6d5376be1edb4d416d56da11e5397a961aca8ae",
			File: "Qwen3.5-2B-Q4_K_M.gguf", SizeBytes: 1280835840, License: "Apache-2.0",
			SHA256: "aaf42c8b7c3cab2bf3d69c355048d4a0ee9973d48f16c731c0520ee914699223"},
		{Name: "qwen3.5-9b", Repo: "unsloth/Qwen3.5-9B-GGUF", Revision: "3885219b6810b007914f3a7950a8d1b469d598a5",
			File: "Qwen3.5-9B-Q4_K_M.gguf", SizeBytes: 5680522464, License: "Apache-2.0",
			SHA256: "03b74727a860a56338e042c4420bb3f04b2fec5734175f4cb9fa853daf52b7e8"},
		{Name: "inkling-2-mini", Repo: "unsloth/Inkling-2-Mini-GGUF", Revision: "8078d149286eec7193795413b9e0643da6d11fa1",
			File: "Inkling-2-Mini-UD-Q4_K_M.gguf", SizeBytes: 16610544608, License: "Apache-2.0",
			SHA256: "78fcedcf93c5d1bfe83e225513b71392bb52259be0eaa5f8899c856a2e5834ae"},
	}
}

// Lookup finds a catalog entry by name.
func Lookup(name string) (Model, bool) { return find(Catalog(), name) }

func find(models []Model, name string) (Model, bool) {
	for _, m := range models {
		if m.Name == name {
			return m, true
		}
	}
	return Model{}, false
}

// runtimeTag is the pinned llama.cpp release.
const runtimeTag = "b13718"

type runtimeAsset struct{ File, SHA256 string }

// runtimes maps GOOS/GOARCH to the llama.cpp release asset.
var runtimes = map[string]runtimeAsset{
	"darwin/arm64": {"llama-b13718-bin-macos-arm64.tar.gz",
		"51e7cdb802fd2cf885bee0ef85ae0af97c4d39527b25d0cc19825ac86fbfd852"},
	"linux/amd64": {"llama-b13718-bin-ubuntu-x64.tar.gz",
		"0aeb71e7a2227da4e52ce64b9af50a5eb7d232730f846cd3d586392cbd50e0ff"},
	"linux/arm64": {"llama-b13718-bin-ubuntu-arm64.tar.gz",
		"1c5379eb3ff660da4472248c08b17ea96bba4b433c4350ce69fe2aa017d7891b"},
}
