// Package notify is the action step type notify.send: one message to a
// chat integration (Slack, Mattermost or Discord incoming webhook) an
// admin set up. The integrations client caps the text to the service's
// limit and defuses mass mentions; the workflow only names the
// integration, never its webhook address. The note and the preview say when
// the text is cut (steps.IntegrationInfo.MessageCut).
//
// A message is sent through steps.SendOnce and is never sent twice: a
// message whose delivery is unknown after a crash or a timeout fails the
// step with a sentence (retrying the step sends it again), and one that
// never left is retried. Empty text skips the step. A dry run sends
// nothing and previews the text.
package notify
