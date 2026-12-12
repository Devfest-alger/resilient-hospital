# Security audit: test results

Made by `./demo/audit/tests.sh` on 2026-12-12, Go 1.27.5, Darwin.
Line numbers are those of [security-audit.md](security-audit.md); L is [law-25-11.md](law-25-11.md). The attacks on the running
hospitals are in [attacks-results.md](attacks-results.md).

| Line | Control | Date | Result | Tests |
|---|---|---|---|---|
| 1 | Department node: sessions | 2026-12-12 | passed, 7 tests | `TestNurseSignsInOnMaternityOnly`, `TestSixthTryWaits`, `TestIdleLocks`, `TestSessionEnds`, `TestNewPasswordEndsSessions`, `TestAdministratorSeesNothingMedical`, `TestClerkSeesNoResult` (internal/staff) |
| 3 | Between departments | 2026-12-12 | passed, 6 tests | `TestPinnedPeersConnect`, `TestUnknownClientRefused`, `TestUnknownServerRefused`, `TestClientWithoutCertificateRefused`, `TestPlainHTTPRefused`, `TestPeerNameDeniesByDefault` (internal/nodetls) |
| 4 | Screens on the hospital network | 2026-12-12 | passed, 5 tests | `TestOtherAuthorityIsNotTrusted`, `TestPlainHTTPRedirectsOrIsRefused`, `TestSessionCookie`, `TestSecureHeaders`, `TestCaptureShowsNoReadablePassword` (internal/lanhttps) |
| 5 | Gateway keys: files | 2026-12-12 | passed, 3 tests | `TestKeyringFile`, `TestADestroyedKeyCannotOpenAnOldRecord`, `TestTurnMakesANewKeyEachWeek` (internal/envelope) |
| 5 | Gateway keys: sealed copy | 2026-12-12 | passed, 4 tests | `TestAnyTwoPartsRebuildTheKey`, `TestOnePartOpensNothing`, `TestWrongPartsAreRefused`, `TestSealedPartsOpenOnlyForTheirHolder` (internal/recovery) |
| 6 | Between hospitals: peer port | 2026-12-12 | passed, 7 tests | `TestAKeyOutsideTheListIsRefusedAndLogged`, `TestACallerAnnouncingAnotherNameIsRefused`, `TestAnImpostorServerIsRefused`, `TestRemovingAHospitalFromTheListCutsItOff`, `TestOldTLSAndPlainHTTPAreRefused`, `TestRequestsAboveTheHourlyLimitAreRefusedAndLogged`, `TestOneHospitalCannotHoldHundredsOfConnections` (internal/network/peer) |
| 7 | Signed list of hospitals | 2026-12-12 | passed, 6 tests | `TestOneSignatureIsRefused`, `TestOlderVersionIsRefused`, `TestChangedKeyWithoutTwoSignaturesIsRefusedAndNamed`, `TestNewKeyCannotVouchForItself`, `TestEveryByteIsProtected`, `TestRemovedHospitalCanNoLongerSignEntries` (internal/network/directory) |
| 7 | Signed list: majority rule | 2026-12-12 | passed, 6 tests | `TestDJoinsWithTwoOfThree`, `TestFourHospitalsNeedThree`, `TestAChangedKeyCannotSign`, `TestDroppingTheRuleNeedsTheMajority`, `TestALaboratoryNeitherSignsNorCounts`, `TestListsWithoutARuleAreUnchanged` (internal/network/directory) |
| 7 | Agreed list | 2026-12-12 | passed, 2 tests | `TestAListIsAgreedLikeAnyEntry`, `TestAListMissedWhileOffIsCaughtUp` (internal/network/agree) |
| 7b | Invitation | 2026-12-12 | passed, 4 tests | `TestAnInvitationIsUsedOnceByItsNameInTime`, `TestTwoTriesAtOnceOneWins`, `TestForgedInvitationsAreRefused`, `TestTheAuthorMustBeThisHospital` (internal/network/invite) |
| 7c | Join | 2026-12-12 | passed, 5 tests | `TestDJoinsWithTwoApprovals`, `TestTheDoorChecksTheInvitation`, `TestTheDoorRefusesMore`, `TestCheckRefusesAnyOtherChange`, `TestARequestGoesStale` (internal/network/join) |
| 8 | Shared entries: sealing | 2026-12-12 | passed, 8 tests | `TestWrongReceiver`, `TestContentIsHidden`, `TestAnyChangedByteIsRefused`, `TestResealedForAnotherHospital`, `TestUnknownHospital`, `TestRemovedHospital`, `TestEveryEntryHasItsOwnKey`, `TestRecordsOfDifferentSizesLookTheSame` (internal/envelope) |
| 8 | Shared entries: agreement | 2026-12-12 | passed, 5 tests | `TestReplayAndRepeats`, `TestTheSameAnswersEverywhere`, `TestALaterHospitalCannotSteer`, `TestAPartnerNeverVotes`, `TestALostDiskNeverErasesAnAgreedEntry` (internal/network/agree) |
| 9 | Access to a shared file | 2026-12-12 | passed, 6 tests | `TestNothingLeavesWithoutPressingShare`, `TestRefusedReadIsAudited`, `TestNoAccessCannotReadACopy`, `TestARefusedGrantGivesNoKeys`, `TestTheKeysOfARefusedGrantAreNotUsed`, `TestOnlyAnAuthorizedPersonExports` (internal/network/shared) |
| 10 | Finding a patient by NIN | 2026-12-12 | passed, 1 tests | `TestARefusedEntryDoesNotTakeANIN` (internal/network/shared) |
| 12 | Courier bundles | 2026-12-12 | passed, 9 tests | `TestChangedHeaderIsRejected`, `TestSwappedSignatureIsRejected`, `TestUnknownSignerIsRejected`, `TestReplayedBundleIsRejected`, `TestOversizedBundleIsRejected`, `TestMalformedCBORIsRejected`, `TestWrongDestinationIsRejected`, `TestBundledMessageIsLockedForTheDestinationOnly`, `TestNothingDeletedWithoutValidReceipt` (internal/courier) |
| 13 | Incoming records wait | 2026-12-12 | passed, 5 tests | `TestWrongNationalNumberStaysHeldAndChangesNoFile`, `TestNothingHeldAppearsInTheFile`, `TestRefuseKeepsItOutOfEveryFile`, `TestDecisionFailsClosedWhenAuditFails`, `TestSameRecordTwiceChangesNothing` (internal/quarantine) |
| 14 | Emergency access (library) | 2026-12-12 | passed, 8 tests | `TestEmergencyWithAReason`, `TestEmergencyRefused`, `TestOnlyTheSummaryCanLeave`, `TestEmergencyLimit`, `TestPharmacyClaimsToBeAHospital`, `TestAnyChangedBitIsDenied`, `TestNoLogNoAccess`, `TestRuleWithAnErrorIsDenied` (internal/access) |
| 15 | Audit: chain | 2026-12-12 | passed, 7 tests | `TestEditedLineIsNamed`, `TestRemovedLineIsNamed`, `TestReorderedLinesAreNamed`, `TestProgramCannotEditOrDelete`, `TestDeniedAttemptIsRecorded`, `TestCompareNamesAnEditedLine`, `TestCompareFindsLinesCutFromTheEnd` (internal/audit) |
| 15 | Audit: shared checkpoints | 2026-12-12 | passed, 3 tests | `TestAuditCheckpoint`, `TestAuditCheckpointFindsCutLines`, `TestAuditCheckpointOfAnotherHospital` (internal/network/agree) |
| 16 | Backup | 2026-12-12 | passed, 5 tests | `TestRestoreRefusesAnotherKey`, `TestRestoreRefusesTamperedFile`, `TestRestoreRefusesForgedArchives`, `TestKeysAreStrict`, `TestRestoreNeverWritesOverData` (internal/backup) |
| 17 | Partner access | 2026-12-12 | passed, 5 tests | `TestAGrantCoversOneKindOfWork`, `TestAPartnerIsRefusedAnyOtherPatient`, `TestAPartnerResultWaitsForAPerson`, `TestAForgedPartnerResultIsRefused`, `TestAuditFailureStopsPartnerActions` (internal/network/partner) |
| 18 | Test page (demo only) | 2026-12-12 | passed, 4 tests | `TestReceivedTextIsNeverHTML`, `TestTheSwitchOnlyWithDemo`, `TestAnotherSiteCannotAct`, `TestOnlyKnownHostNames` (internal/testpage) |
| L | Law 25-11, 41 bis 3: the log | 2026-12-12 | passed, 4 tests | `TestDeniedAttemptIsRecorded`, `TestProgramCannotEditOrDelete`, `TestViewWithoutReasonIsRefusedAndRecorded`, `TestCompareNamesAnEditedLine` (internal/audit) |
| L | Law 25-11, 41 bis 3: refusals logged | 2026-12-12 | passed, 1 tests | `TestRefusedReadIsAudited` (internal/network/shared) |
| L | Law 25-11, 41 bis 3: each read logged | 2026-12-12 | passed, 3 tests | `TestAReadWritesOneLineWithItsReason`, `TestListsAreLogged`, `TestNoAuditLineNoRead` (internal/hospital) |
| L | Law 25-11, 41 bis 3: shared file read logged | 2026-12-12 | passed, 2 tests | `TestAllowedReadIsAudited`, `TestOnlyAnAuthorizedPersonExports` (internal/network/shared) |
| L | Law 25-11, 41 bis 3: partner results read logged | 2026-12-12 | passed, 1 tests | `TestStaffRelayWorkflow` (internal/network/partner) |
| L | Law 25-11, 3: NIN code (weak pseudonymisation) | 2026-12-12 | passed, 1 tests | `TestARefusedEntryDoesNotTakeANIN` (internal/network/shared) |
| 21 | Open-source libraries | 2026-12-12 | No vulnerabilities found. | `govulncheck ./...` |
