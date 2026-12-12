package forge

// AppRegistration is a form the admin's browser posts to a forge to
// register an App with the addon's settings: the forge shows one confirm
// page and sends the browser back with a one-time code. The server never
// posts it itself, since the App belongs to whoever is signed in there.
type AppRegistration struct {
	// URL is the form's action, carrying the state the forge echoes back.
	URL string `json:"url"`
	// Manifest is the value of the form's one field, "manifest".
	Manifest string `json:"manifest"`
}

// RegisteredApp is what a forge hands out for the code of a finished
// AppRegistration. PrivateKey is a secret: it goes to the connection store
// and nowhere else.
type RegisteredApp struct {
	AppID      string
	Slug       string
	Name       string
	PrivateKey []byte
}
