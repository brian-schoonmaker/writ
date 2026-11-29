# Masks tool arguments in OPA decision logs, which production deployments
# usually ship to a log service. Writ's own audit log stores redacted
# arguments; decision logs keep only the decision and tool metadata.
package system.log

mask contains "/input/args"
