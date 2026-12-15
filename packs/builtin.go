// Package packs embeds the official packs distributed with the CLI plugins.
package packs

import "embed"

//go:embed registry.json */*
var Files embed.FS
