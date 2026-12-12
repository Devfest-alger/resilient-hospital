# The inbound Nebula rules of a hospital, printed as YAML under "firewall:".
# Sourced by demo/network/setup.sh and scripts/guest_test.sh, so the test
# checks the rules the demo runs.
#
# Deny by default. Hospitals reach the peer port 8443, and may ping. A guest,
# a new hospital invited and not yet admitted (#180), reaches the join door
# only. Pharmacies, laboratories and clinics get their own ports when
# something listens on them: until then, nothing. One group per rule: several
# would mean "all of them".
JOIN_PORT=7443
inbound_rules() {
	echo '  inbound:'
	echo '    - { port: 8443, proto: tcp, group: hospital }'
	echo '    - { port: any, proto: icmp, group: hospital }'
	echo "    - { port: $JOIN_PORT, proto: tcp, group: guest }"
}
