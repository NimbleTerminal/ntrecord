package live

import wire "nimbleterminal.dev/ntrecord/live"

// The protocol's types live in the public package; the server uses them by
// these names.
type (
	Error            = wire.Error
	Info             = wire.Info
	Cursor           = wire.Cursor
	Color            = wire.Color
	Style            = wire.Style
	Run              = wire.Run
	Image            = wire.Image
	Status           = wire.Status
	ImagesResult     = wire.ImagesResult
	StatusResult     = wire.StatusResult
	Duration         = wire.Duration
	Region           = wire.Region
	HelloResult      = wire.HelloResult
	ScreenArgs       = wire.ScreenArgs
	ScreenResult     = wire.ScreenResult
	DiffArgs         = wire.DiffArgs
	DiffResult       = wire.DiffResult
	KeyArgs          = wire.KeyArgs
	TypeArgs         = wire.TypeArgs
	PasteArgs        = wire.PasteArgs
	MouseArgs        = wire.MouseArgs
	StatusMatch      = wire.StatusMatch
	WaitArgs         = wire.WaitArgs
	WaitResult       = wire.WaitResult
	RevResult        = wire.RevResult
	InputResult      = wire.InputResult
	ShotArgs         = wire.ShotArgs
	ShotResult       = wire.ShotResult
	MarkArgs         = wire.MarkArgs
	KeyframeResult   = wire.KeyframeResult
	ScrollbackArgs   = wire.ScrollbackArgs
	ScrollbackResult = wire.ScrollbackResult
	ResizeArgs       = wire.ResizeArgs
	EventsArgs       = wire.EventsArgs
	Event            = wire.Event
	ExportArgs       = wire.ExportArgs
	ExportResult     = wire.ExportResult
	StopArgs         = wire.StopArgs
	StopResult       = wire.StopResult
)

const (
	Protocol       = wire.Protocol
	CodeTimeout    = wire.CodeTimeout
	CodeExited     = wire.CodeExited
	CodeBadRequest = wire.CodeBadRequest
	CodeUnknownKey = wire.CodeUnknownKey
	CodeRevExpired = wire.CodeRevExpired
	CodeReadOnly   = wire.CodeReadOnly
	CodeMouseOff   = wire.CodeMouseOff
	CodeInternal   = wire.CodeInternal
)
