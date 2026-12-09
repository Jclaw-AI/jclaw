package call

func (s *Service) goBackground(fn func()) {
	s.backgroundWork.Add(1)
	go func() {
		defer s.backgroundWork.Done()
		fn()
	}()
}

func (s *Service) waitBackgroundWork() {
	s.backgroundWork.Wait()
}
