# Recovering a destroyed hospital's keys (#19)

Until now one backup hospital held the whole key of another (M3-12, open
question 4). With #19 no single place outside a hospital holds its whole key:
the key is cut in three parts, and any two rebuild it.

## Which key is split

The **backup private key** of a hospital: the age key made by
`hospital backup keygen`, which opens that hospital's encrypted backups (#47).

Nothing else is split:

- A live hospital's signing and sealing keys (`<hospital>.key`) are never in a
  backup and are not split. A destroyed hospital makes new ones, and the other
  hospitals accept them with a new signed directory (`docs/directory.md`).
- Node keys, TLS keys and Nebula keys are made again on the new machines.

What a rebuilt key gives back: everything in A's backup, that is A's databases
and public files (`SETUP.md`, "Backup and restore").

## The three parts

```mermaid
flowchart LR
    Key[A's backup private key] -->|shamir.Split 3, 2| P1[Part 1]
    Key --> P2[Part 2]
    Key --> P3[Part 3]
    P1 -->|HPKE to B's sealing key| B[B: A-recovery-B.part]
    P2 -->|HPKE to C's sealing key| C[C: A-recovery-C.part]
    P3 -->|printed| E[Sealed envelope: A-recovery-envelope.txt]
    B & C & E -->|any two| Rebuild[Rebuild, key check, restore]
```

- The split is Shamir's secret sharing from `github.com/corvus-ch/shamir`
  (`Split(secret, 3, 2)` and `Combine`). We wrote no cryptography.
- **B's and C's parts** are sealed with HPKE (crypto/hpke, the same suite as
  records: X25519, HKDF-SHA256, ChaCha20-Poly1305) to the holder's sealing key
  from the **signed directory**. Only the holder's private sealing key, in its
  `<hospital>.key`, opens it. The seal is bound to the hospital and the holder:
  a part relabelled for another holder does not open.
- **The envelope part** is plain text, made to be printed and sealed in an
  envelope kept in a safe away from A, B and C's servers (for example, the
  health directorate's safe).
- Each part says which hospital's key it is, who holds it, its x value, the
  format version, a random split number shared by the three parts of one
  split, the backup **public** key, and a SHA-256 checksum. The file is 0600 and
  never replaces an existing file.

### What one part gives

Nothing. With two of three, one share is independent of the key: every key is
equally likely to anyone holding one part. The program refuses to rebuild from
fewer than two parts, before calling the library.

### The library checks nothing, so we do

`Combine` returns a wrong key, silently, for wrong parts. So:

1. A part whose checksum, version, names, x value or length is wrong is
   refused when it is read and again before `Combine`.
2. Fewer than two parts, more than three, the same part or holder twice, parts
   of different splits, of another hospital or of another public key are
   refused before `Combine`.
3. **Key check:** the rebuilt bytes must parse as a backup private key whose
   public key is the one written in the parts, the key that encrypts the
   hospital's backups. Otherwise they are overwritten and refused, never used.
4. The restore then has to open the backup with that key, and the backup must
   be of the configured hospital (`finishRestore`).

Shares, the rebuilt bytes and the key file's text are overwritten after use.
The age key object made from them lives until the restore ends: Go cannot
promise to wipe it.

## Commands

```sh
# At A, once, with A's backup private key and A's accepted directory:
hospital recovery split -hospital A -identity backup.key -data <A's data folder> -holders B,C -out <folder>
#   writes A-recovery-B.part, A-recovery-C.part, A-recovery-envelope.txt (0600)

# At B, on B's machine, only after the decision below:
hospital recovery open -part A-recovery-B.part -key B.key -out A-part-B.txt

# On A's new, empty machine, or at C (the backup hospital), with two parts:
hospital recovery restore -config a.yaml -part A-part-B.txt -part A-recovery-C.part -key C.key -from a.backup
hospital recovery restore -config a.yaml -part A-recovery-C.part -key C.key -part A-recovery-envelope.txt -from a.backup
```

A holder's private key never leaves its hospital: B opens its part on its own
machine and a person carries the opened part. The rebuilt key is never written
to disk: `restore` rebuilds it in memory and restores at once.

## Procedure: who decides that a hospital is lost

A part is opened only after a written decision that the hospital is lost.

1. **Who may ask:** A's director, or, if A cannot be reached, the director of
   B or of C.
2. **What "lost" means:** A's data cannot be read on any of its machines, and
   A's own offline copy of the backup key cannot be found or reached within
   24 hours. If A's own copy is found, use it (`hospital backup restore`): the
   parts stay sealed.
3. **Who decides:** two of the three directors (A, B, C) sign a dated decision
   naming the hospital, the backup file to restore and the machine that will
   receive it. One director alone never decides. A's director signs if A's
   director can be reached; if not, B and C decide together.
4. **Who carries out:** the administrators of the two holders whose parts are
   used, together, with a witness from the other hospital if possible. Each
   holder opens its own part on its own machine, or the envelope is opened in
   front of both. The audit trail of the restored node and the signed
   decision are kept together.
5. **After the restore:**
   - Destroy the opened part files and keep the opened envelope with the
     decision.
   - Make a **new** backup key at A (`hospital backup keygen`), take a new
     backup, and split the new key again: the old parts have been seen.
   - A makes new hospital keys and a new signed directory is agreed
     (`docs/directory.md`).

### When the parts are made or changed

- Split once at A, then destroy every **other** whole copy of A's backup key,
  including the one the backup hospital held under M3-12. A keeps its own
  offline copy for ordinary restores; it is lost with A.
- Split again when a holder's sealing key changes in the directory, when a
  part is lost or seen, or when the backup key changes. A new split makes the
  old parts useless together with the new ones (different split numbers).

## What is still at risk

- **Two holders lost at once** (for example, B destroyed and the envelope
  lost): A's key cannot be rebuilt; A's own offline copy is then the only one.
- **Two holders agreeing without a decision** can rebuild A's key. The written
  procedure and the audit are the control; the program cannot tell.
- **The envelope is plain text.** Whoever opens it holds one part: nothing
  alone, but one of the two needed.
- **A holder's key file lost**: its part cannot be opened; the two other parts
  are still enough. Split again soon.
