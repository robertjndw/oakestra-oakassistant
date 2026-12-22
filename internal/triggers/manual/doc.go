// Package manual is the trigger manual.started: an admin starts a run from
// the workflow's page (POST /admin/v1/workflows/{id}/runs with inputs).
// The trigger's fields input declares the form (workflow.ParseFields:
// text, longtext, choice, boolean, number, integer, with label,
// description, required, default, enum, min, max and max_length);
// workflow.FillForm checks the values and fills defaults, with problems
// named inputs.<field>. Its runs are manual, never capped; event.inputs
// holds the typed values and event.by the admin.
//
// Another workflow's workflow.call step fills the same form through the
// same Manual, so its values meet exactly the checks an admin's do; the run
// it starts has no event.by (nobody vouched for the values) and is
// automatic when the calling run is. event.inputs is never trusted text in
// either case: every reference to it is templated, so agents get it fenced
// and comments defuse it.
package manual
