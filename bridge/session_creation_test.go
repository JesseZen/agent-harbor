package main

func createSessionIntent(d sessionDraft, _ string, instance *magpieInstance) (session, error) {
	creation, err := prepareSessionIntent(d, instance)
	if err != nil {
		return session{}, err
	}
	return saveSessionCreationDirect(creation)
}
