package gobspect

// HostileStreams exposes the hostile streams from hardening_test.go to the
// external test package, which seeds FuzzDecode with them.
var HostileStreams = hostileStreams

// IsMechanicalTypeName exposes isMechanicalTypeName to the external test
// package.
var IsMechanicalTypeName = isMechanicalTypeName

// StatsRetaining is Stats with a decoder that keeps every value it decodes,
// as Collect does: the reference that FuzzDecode holds Stats to.
func (s *Stream) StatsRetaining() (*Stats, error) { return s.stats(false) }
