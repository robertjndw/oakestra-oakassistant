// Package safetext holds the helpers that make model text safe to put in a
// forge comment or review: SafeText (no notifying mentions, no bot markers),
// Code and CodeBlock (spans and fences no content can close), Clip and
// OneLine, and the comment size limit (CapComment). The step types and
// legacyimport both render model output, so there is one copy of every
// function that guards against what an issue or a pull request can make the
// model write. It imports only forge, for the size limit a forge declares.
package safetext
