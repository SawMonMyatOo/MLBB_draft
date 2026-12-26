package api

import "errors"

// Sentinel errors for the frame, media library, casters and series APIs. The
// HTTP layer maps each to a stable {"error","code"} response.
var (
	ErrProfileActive    = errors.New("profile is active")
	ErrProfileLast      = errors.New("at least one profile is required")
	ErrProfileNotFound  = errors.New("profile not found")
	ErrProfileExists    = errors.New("profile id already exists")
	ErrNoWorkingCopy    = errors.New("no working copy to publish")
	ErrMediaNotFound    = errors.New("media item not found")
	ErrMediaInUse       = errors.New("media item is in use")
	ErrFolderNotFound   = errors.New("folder not found")
	ErrFolderExists     = errors.New("folder already exists")
	ErrFolderNotEmpty   = errors.New("folder is not empty")
	ErrFolderSystem     = errors.New("system folder cannot be deleted")
	ErrCasterNotFound   = errors.New("caster not found")
	ErrCasterLimit      = errors.New("at most 6 casters are allowed")
	ErrUnsupportedMedia = errors.New("unsupported media type")
)
