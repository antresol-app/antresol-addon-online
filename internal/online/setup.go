package online

// SetupChanged forgets what Lampac's sources answered so far: their settings
// (an account, a proxy) have changed, and a title's list is kept for hours.
// The marks of the sources that refused their media or needed a Lampa client
// go too, here and as saved, for all of them: a source's id is not always the
// name of its settings, and what still refuses is marked again by its next
// play.
func (s *Service) SetupChanged() {
	if s == nil {
		return
	}
	s.init()
	s.setup.Add(1)
	s.events.clear()
	s.levels.clear()
	s.calls.clear()
	s.offerMiss.clear()
	s.wmu.Lock()
	clear(s.ways)
	s.wmu.Unlock()

	s.rmu.Lock()
	had := len(s.rch) > 0
	s.rch = nil
	if had {
		s.rver++
	}
	ver := s.rver
	s.rmu.Unlock()
	if had {
		s.saveRch(nil, ver)
	}

	// the substitutes stay known (they are files); what was proven is asked anew
	s.pmu.Lock()
	clear(s.proven)
	clear(s.substituted)
	s.pmu.Unlock()

	s.fmu.Lock()
	if len(s.refused) == 0 {
		s.fmu.Unlock()
		return
	}
	clear(s.refused)
	s.saveRefused()
}
