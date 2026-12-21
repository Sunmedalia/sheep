//go:build !windows

package terminal

// Local Unix sessions use the foreground process group instead.
func (s *Session) inspectDirectProgram() Inspection { return Inspection{} }
