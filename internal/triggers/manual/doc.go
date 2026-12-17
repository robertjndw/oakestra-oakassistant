// Package manual is the trigger manual.started: an admin starts a run from
// the workflow's page (POST /admin/v1/workflows/{id}/runs with inputs).
// The trigger's fields input declares the form (workflow.ParseFields:
// text, longtext, choice, boolean, number, integer, with label,
// description, required, default, enum, min, max and max_length);
// workflow.FillForm checks the values and fills defaults, with problems
// named inputs.<field>. Its runs are manual, never capped; event.inputs
// holds the typed values and event.by the admin.
package manual
