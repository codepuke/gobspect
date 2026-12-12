package gobspect

// HostileStreams exposes the hostile streams from hardening_test.go to the
// external test package, which seeds FuzzDecode with them.
var HostileStreams = hostileStreams

// IsMechanicalTypeName exposes isMechanicalTypeName to the external test
// package.
var IsMechanicalTypeName = isMechanicalTypeName
