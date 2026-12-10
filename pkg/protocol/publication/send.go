package publication

// ValidateSend checks optional publication metadata before routing or hooks.
// Native sends omit it; Will templates need a bound durable intent before use.
// This validates content only, never permission, Session ownership or execution.
func ValidateSend(value []byte) error {
	if len(value) == 0 {
		return nil
	}
	parsed, err := parseAndValidateEncoded(value)
	if err != nil {
		return err
	}
	if parsed.source == SourceWill && len(parsed.willKeyRaw) == 0 {
		return ErrInvalid
	}
	// Will receives its real expiry basis at append. One is a valid placeholder
	// for this bounded validation; ordinary MQTT retains its ingress clock.
	if parsed.source != SourceAgentGroup && parsed.hasExpiry {
		_, _, err = computeExpiryDeadline(parsed.source, parsed.acceptedAtMS, 1, parsed.expirySec)
		return err
	}
	return nil
}
