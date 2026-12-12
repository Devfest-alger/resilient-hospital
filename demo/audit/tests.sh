#!/usr/bin/env bash
# Runs the tests named in the security audit (docs/security-audit.md), line by
# line, and writes the dated result of each to docs/audit-results.md (#49).
#   ./demo/audit/tests.sh
# The demo proofs (make attacks, check scripts) need the running hospitals:
# their dated results are in docs/attacks-results.md and the PRs.
set -uo pipefail
cd "$(dirname "$0")/../.."
export LC_ALL=C
failed=0
rows=()
day=$(date '+%Y-%m-%d')
# line <id> <component> <package> <tests separated by |>
line() {
	local out code n
	out=$(go test -count=1 -run "^($4)\$" "./internal/$3" -v 2>&1)
	code=$?
	n=$(echo "$out" | grep -c '^--- PASS')
	want=$(echo "$4" | tr '|' '\n' | wc -l | tr -d ' ')
	if [ $code = 0 ] && [ "$n" -ge "$want" ]; then
		echo "ok   $1 $2: $n tests"
		rows+=("| $1 | $2 | $day | passed, $n tests | \`$(echo "$4" | sed 's/|/`, `/g')\` (internal/$3) |")
	else
		echo "FAIL $1 $2"
		rows+=("| $1 | $2 | $day | **FAILED** ($n of $want passed) | \`$(echo "$4" | sed 's/|/`, `/g')\` (internal/$3) |")
		failed=1
	fi
}
line 1 "Department node: sessions" staff 'TestNurseSignsInOnMaternityOnly|TestSixthTryWaits|TestIdleLocks|TestSessionEnds|TestNewPasswordEndsSessions|TestAdministratorSeesNothingMedical|TestClerkSeesNoResult'
line 3 "Between departments" nodetls 'TestPinnedPeersConnect|TestUnknownClientRefused|TestUnknownServerRefused|TestClientWithoutCertificateRefused|TestPlainHTTPRefused|TestPeerNameDeniesByDefault'
line 4 "Screens on the hospital network" lanhttps 'TestOtherAuthorityIsNotTrusted|TestPlainHTTPRedirectsOrIsRefused|TestSessionCookie|TestSecureHeaders|TestCaptureShowsNoReadablePassword'
line 5 "Gateway keys: files" envelope 'TestKeyringFile|TestADestroyedKeyCannotOpenAnOldRecord|TestTurnMakesANewKeyEachWeek'
line 5 "Gateway keys: sealed copy" recovery 'TestAnyTwoPartsRebuildTheKey|TestOnePartOpensNothing|TestWrongPartsAreRefused|TestSealedPartsOpenOnlyForTheirHolder'
line 6 "Between hospitals: peer port" network/peer 'TestAKeyOutsideTheListIsRefusedAndLogged|TestACallerAnnouncingAnotherNameIsRefused|TestAnImpostorServerIsRefused|TestRemovingAHospitalFromTheListCutsItOff|TestOldTLSAndPlainHTTPAreRefused|TestRequestsAboveTheHourlyLimitAreRefusedAndLogged|TestOneHospitalCannotHoldHundredsOfConnections'
line 7 "Signed list of hospitals" network/directory 'TestOneSignatureIsRefused|TestOlderVersionIsRefused|TestChangedKeyWithoutTwoSignaturesIsRefusedAndNamed|TestNewKeyCannotVouchForItself|TestEveryByteIsProtected|TestRemovedHospitalCanNoLongerSignEntries'
line 7 "Signed list: majority rule" network/directory 'TestDJoinsWithTwoOfThree|TestFourHospitalsNeedThree|TestAChangedKeyCannotSign|TestDroppingTheRuleNeedsTheMajority|TestALaboratoryNeitherSignsNorCounts|TestListsWithoutARuleAreUnchanged'
line 7 "Agreed list" network/agree 'TestAListIsAgreedLikeAnyEntry|TestAListMissedWhileOffIsCaughtUp'
line 7b "Invitation" network/invite 'TestAnInvitationIsUsedOnceByItsNameInTime|TestTwoTriesAtOnceOneWins|TestForgedInvitationsAreRefused|TestTheAuthorMustBeThisHospital'
line 7c "Join" network/join 'TestDJoinsWithTwoApprovals|TestTheDoorChecksTheInvitation|TestTheDoorRefusesMore|TestCheckRefusesAnyOtherChange|TestARequestGoesStale'
line 8 "Shared entries: sealing" envelope 'TestWrongReceiver|TestContentIsHidden|TestAnyChangedByteIsRefused|TestResealedForAnotherHospital|TestUnknownHospital|TestRemovedHospital|TestEveryEntryHasItsOwnKey|TestRecordsOfDifferentSizesLookTheSame'
line 8 "Shared entries: agreement" network/agree 'TestReplayAndRepeats|TestTheSameAnswersEverywhere|TestALaterHospitalCannotSteer|TestAPartnerNeverVotes|TestALostDiskNeverErasesAnAgreedEntry'
line 9 "Access to a shared file" network/shared 'TestNothingLeavesWithoutPressingShare|TestRefusedReadIsAudited|TestNoAccessCannotReadACopy|TestARefusedGrantGivesNoKeys|TestTheKeysOfARefusedGrantAreNotUsed|TestOnlyAnAuthorizedPersonExports'
line 10 "Finding a patient by NIN" network/shared 'TestARefusedEntryDoesNotTakeANIN'
line 12 "Courier bundles" courier 'TestChangedHeaderIsRejected|TestSwappedSignatureIsRejected|TestUnknownSignerIsRejected|TestReplayedBundleIsRejected|TestOversizedBundleIsRejected|TestMalformedCBORIsRejected|TestWrongDestinationIsRejected|TestBundledMessageIsLockedForTheDestinationOnly|TestNothingDeletedWithoutValidReceipt'
line 13 "Incoming records wait" quarantine 'TestWrongNationalNumberStaysHeldAndChangesNoFile|TestNothingHeldAppearsInTheFile|TestRefuseKeepsItOutOfEveryFile|TestDecisionFailsClosedWhenAuditFails|TestSameRecordTwiceChangesNothing'
line 14 "Emergency access (library)" access 'TestEmergencyWithAReason|TestEmergencyRefused|TestOnlyTheSummaryCanLeave|TestEmergencyLimit|TestPharmacyClaimsToBeAHospital|TestAnyChangedBitIsDenied|TestNoLogNoAccess|TestRuleWithAnErrorIsDenied'
line 15 "Audit: chain" audit 'TestEditedLineIsNamed|TestRemovedLineIsNamed|TestReorderedLinesAreNamed|TestProgramCannotEditOrDelete|TestDeniedAttemptIsRecorded|TestCompareNamesAnEditedLine|TestCompareFindsLinesCutFromTheEnd'
line 15 "Audit: shared checkpoints" network/agree 'TestAuditCheckpoint|TestAuditCheckpointFindsCutLines|TestAuditCheckpointOfAnotherHospital'
line 16 "Backup" backup 'TestRestoreRefusesAnotherKey|TestRestoreRefusesTamperedFile|TestRestoreRefusesForgedArchives|TestKeysAreStrict|TestRestoreNeverWritesOverData'
line 17 "Partner access" network/partner 'TestAGrantCoversOneKindOfWork|TestAPartnerIsRefusedAnyOtherPatient|TestAPartnerResultWaitsForAPerson|TestAForgedPartnerResultIsRefused|TestAuditFailureStopsPartnerActions'
line 18 "Test page (demo only)" testpage 'TestReceivedTextIsNeverHTML|TestTheSwitchOnlyWithDemo|TestAnotherSiteCannotAct|TestOnlyKnownHostNames'
line L "Law 25-11, 41 bis 3: the log" audit 'TestDeniedAttemptIsRecorded|TestProgramCannotEditOrDelete|TestViewWithoutReasonIsRefusedAndRecorded|TestCompareNamesAnEditedLine'
line L "Law 25-11, 41 bis 3: refusals logged" network/shared 'TestRefusedReadIsAudited'
line L "Law 25-11, 41 bis 3: each read logged" hospital 'TestAReadWritesOneLineWithItsReason|TestListsAreLogged|TestNoAuditLineNoRead'
line L "Law 25-11, 41 bis 3: shared file read logged" network/shared 'TestAllowedReadIsAudited|TestOnlyAnAuthorizedPersonExports'
line L "Law 25-11, 41 bis 3: partner results read logged" network/partner 'TestStaffRelayWorkflow'
line L "Law 25-11, 3: NIN code (weak pseudonymisation)" network/shared 'TestARefusedEntryDoesNotTakeANIN'

scan=$(go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./... 2>&1 | tail -1)
case "$scan" in "No vulnerabilities found.") echo "ok   21 libraries: $scan" ;; *) echo "FAIL 21 libraries: $scan"; failed=1 ;; esac
rows+=("| 21 | Open-source libraries | $day | $scan | \`govulncheck ./...\` |")
{
	echo "# Security audit: test results"
	echo
	echo "Made by \`./demo/audit/tests.sh\` on $day, Go $(go env GOVERSION | sed 's/go//'), $(uname -s)."
	echo "Line numbers are those of [security-audit.md](security-audit.md); L is [law-25-11.md](law-25-11.md). The attacks on the running"
	echo "hospitals are in [attacks-results.md](attacks-results.md)."
	echo
	echo "| Line | Control | Date | Result | Tests |"
	echo "|---|---|---|---|---|"
	printf '%s\n' "${rows[@]}"
} >docs/audit-results.md
echo "Results: docs/audit-results.md"
exit $failed
