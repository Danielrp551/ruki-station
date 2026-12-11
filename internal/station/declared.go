package station

// ConfigDeclarations returns this machine's config root, where the config
// group keeps its declarations, and this machine's id, under which the root
// declares what is this machine's own (design 33: config launchers reads the
// profiles it enables there). It reads nothing else and reaches no remote.
func (s Station) ConfigDeclarations() (root, machine string, err error) {
	c := s.Config()
	id, err := c.identity(false)
	if err != nil {
		return "", "", err
	}
	root, err = c.Root()
	if err != nil {
		return "", "", err
	}
	return root, id.Machine, nil
}
