package web

const keysPath = "/api/v1/settings/archive-keys"

func (s *Server) getSettings(c *call) (answer, error) {
	settings, err := s.deps.Settings.Get(c.r.Context(), c.user.Actor)
	if err != nil {
		return answer{}, err
	}
	return ok(newSettingsView(settings)), nil
}

func (s *Server) getKeys(c *call) (answer, error) {
	state, err := s.deps.Keys.State(c.r.Context(), c.user.Actor)
	if err != nil {
		return answer{}, err
	}
	return ok(newKeysView(state)), nil
}

// keysRequest holds the only secrets that a page ever sends besides a login
// link. They go to the use case and nowhere else.
type keysRequest struct {
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
}

func (s *Server) putKeys(c *call) (answer, error) {
	var request keysRequest
	if err := c.read(&request); err != nil {
		return answer{}, err
	}
	state, err := s.deps.Keys.Set(c.r.Context(), c.user.Actor, request.AccessKey, request.SecretKey)
	if err != nil {
		return answer{}, err
	}
	return ok(newKeysView(state)), nil
}
