// Package config parses the server's environment.
//
// Every setting is an OAS_* variable; the struct tags in config.go are the
// source of truth for names and defaults. Load validates after parsing and
// reports every problem in one error, so helpers like AbstractorURL can
// trust their input and an operator fixes the environment in one round.
//
// OAS_ADMIN_AUTH=none is refused unless OAS_ADMIN_LISTEN binds only a
// loopback address, because without a login anyone who reaches the admin
// listener is an admin; OAS_ADMIN_AUTH_NONE_ANY_ADDRESS lifts that for
// containers whose admin port is published on 127.0.0.1. Warnings names
// both at start.
//
// Some values (the runner image) only seed a runtime setting stored in the
// database; the code that reads both decides which one wins.
//
// OAS_SECRET_KEY is decoded into SecretKey, whose String and LogValue never
// print the key. config does not import other internal packages; store gets
// the raw key bytes from cmd.
package config
