---
type: guide
scope: awl-worklog
agent: codex
status: active
created: 2026-11-09
updated: 2026-12-22
aliases:
  - MuleSoft startup guide
  - Start a Mule application
  - Mule EE local runtime runbook
tags: [guide, mulesoft, mule, mule-ee, anypoint-studio, startup, deployment, cli, apikit]
---

# Start a MuleSoft application locally — complete command-line runbook

**Find this guide:** [Guide index](README.md) → MuleSoft startup. Search for `mulesoft`, `startup`, `mule-ee`, or `running-mulesoft-applications`.

**Scope:** local development and verification on this Mac using the Studio-bundled Mule Enterprise Edition runtime. The recorded successful startup is **Mule EE 4.11.0, build 7d33c150, JDK 17.0.12**, in **testing mode**. Production licensing/deployment is a separate procedure.

**Evidence boundary:** the final 2026-11-11 run confirmed stable startup, deployment of the original application with APIKit 1.11.11 and nine real HTTP requests. Standalone execution required both testing mode and the temporary Studio Checker adjustment described below; the original agent configuration was restored afterward. The linked research contains the fresh two-runtime results and remaining differences. Updating this guide does not start, stop or deploy anything.

## Quick start: the command that successfully started this runtime

Run in an interactive terminal, or request a PTY when using an execution tool:

**Standalone prerequisite:** check section **3a** first. In the recorded installation, `studioCheckerEnabled: true` caused the agent to stop the container because its Studio IDE liveness lock was stale. The command below alone can therefore start a runtime that immediately shuts down. A normal Studio-managed runtime should retain its IDE supervision.

```bash
MULE_HOME="/Applications/AnypointStudio.app/Contents/Eclipse/plugins/org.mule.tooling.server.4.11.ee_7.24.0.202602021436/mule" \
MULE_BASE="/Applications/AnypointStudio.app/Contents/Eclipse/plugins/org.mule.tooling.server.4.11.ee_7.24.0.202602021436/mule" \
JAVA_HOME="/Applications/AnypointStudio.app/Contents/Eclipse/plugins/org.mule.tooling.jdk.macosx.x86_64_1.4.1/Contents/Home" \
"/Applications/AnypointStudio.app/Contents/Eclipse/plugins/org.mule.tooling.server.4.11.ee_7.24.0.202602021436/mule/bin/mule" console -M-Dmule.testingMode
```

The `-M-Dmule.testingMode` property reproduces the development/testing startup shown in the successful log. The same console invocation without it previously failed with `Couldn't validate license key!`. Use testing mode only for the intended local development environment; successful testing-mode startup does not establish production license validity. Never change license files to reproduce a run.

Continue with the steps below to select/build the application, deploy it, verify its listener and clean up.

## 1. Set paths and select the exact runtime

The following paths are the concrete example used in the investigation. Change them explicitly when using a different runtime or application:

```bash
export MULE_RT="/Applications/AnypointStudio.app/Contents/Eclipse/plugins/org.mule.tooling.server.4.11.ee_7.24.0.202602021436/mule"
export MULE_JAVA_HOME="/Applications/AnypointStudio.app/Contents/Eclipse/plugins/org.mule.tooling.jdk.macosx.x86_64_1.4.1/Contents/Home"
export MULE_PROJECT="/Users/gbartoloni/projects/learning/musek/examples/mule-test-backend-original"
export MULE_APP_JAR="$MULE_PROJECT/target/mule-test-backend-original-1.0.0-SNAPSHOT-mule-application.jar"
export MULE_DEPLOYMENT_NAME="mule-test-backend-original"
export MULE_EVIDENCE_DIR="$(mktemp -d /private/tmp/mule-local-evidence-XXXXXX)"
chmod 700 "$MULE_EVIDENCE_DIR"
printf '%s\n' "$MULE_EVIDENCE_DIR"
```

Keep the printed evidence path. When opening a second terminal, set the same variables there, including that existing evidence path rather than creating a second directory.

Studio provides two possible layouts:

| Layout | Example | How to choose |
| --- | --- | --- |
| Plugin-bundled distribution | `…/Eclipse/plugins/org.mule.tooling.server.4.11.ee_7.24.0.202602021436/mule` | This is the path used by the successful testing-mode startup above. |
| Materialized Studio instance | `…/Eclipse/configuration/org.eclipse.osgi/409/data/.runtimes/tooling-7xkjavj5` | An alternative instance; inspect its current configuration and startup independently. |

Both layouts can be usable. Directory location alone proves neither license validity nor readiness. Paths, Studio IDs and versions can change after upgrades.

Discover available installations if needed:

```bash
ls -d /Applications/AnypointStudio.app/Contents/Eclipse/plugins/org.mule.tooling.server.* 2>/dev/null
ls -d /Applications/AnypointStudio.app/Contents/Eclipse/configuration/org.eclipse.osgi/*/data/.runtimes/tooling-* 2>/dev/null
```

## 2. Check configuration, Java and the listener port

```bash
test -x "$MULE_RT/bin/mule"
test -f "$MULE_RT/conf/wrapper.conf"
test -x "$MULE_JAVA_HOME/bin/java"
"$MULE_JAVA_HOME/bin/java" -version
ls -la "$MULE_RT/apps"
lsof -nP -iTCP:8080 -sTCP:LISTEN
```

Stop and investigate if a required path is missing. An empty `lsof` result means no listener was found; a running Mule container with no deployed application may also have no application listener yet. Do not start a second instance or terminate an existing process without identifying its owner.

The canonical example's `config.xml` declares port **8080**. Other applications can use different ports. Read their listener configuration and property files; do not assume this example's port applies globally.

Two different license mechanisms can be present:

| File | Purpose |
| --- | --- |
| `conf/muleLicenseKey.lic` | Mule EE license file used by the normal licensing path. Presence alone does not establish validity. |
| `conf/wrapper-license.conf` | Tanuki Java Service Wrapper licensing/configuration. Its successful banner does not prove Mule EE license validation succeeded. |

Check presence without printing keys:

```bash
ls -l "$MULE_RT/conf/muleLicenseKey.lic" "$MULE_RT/conf/wrapper-license.conf" 2>/dev/null
```

**Tanuki syntax:** `#include` is an include directive in wrapper configuration. Do not treat it as a shell comment and remove the hash. Never copy license contents into a report, repository, screenshot or shared command output.

## 3. Obtain or build the deployable Mule application

Use the original Mule application project. In this repository, `examples/mule-test-backend-original` is the Mule application; `examples/mule-test-backend` is the migrated Muse application.

If a suitable deployable JAR already exists, keep it unchanged and record its checksum. Otherwise package the Mule project with its required Java version:

```bash
JAVA_HOME="$MULE_JAVA_HOME" mvn -f "$MULE_PROJECT/pom.xml" clean package
```

For large build output in an agent session, apply the repository's RTK convention (`rtk mvn ...`). Packaging is not publication. Do not invoke deploy/release goals for this procedure.

Check the resulting artifact and its packaged runtime requirements:

```bash
test -f "$MULE_APP_JAR"
shasum -a 256 "$MULE_APP_JAR" | tee "$MULE_EVIDENCE_DIR/application-sha256.txt"
unzip -p "$MULE_APP_JAR" META-INF/mule-artifact/mule-artifact.json
```

For another project, adjust `MULE_APP_JAR` to the actual deployable in `target/`. Do not deploy an unrelated plain library JAR. The packaged descriptor may require `MULE_EE` even when the source descriptor does not say so. EE components such as `ee:transform` require a compatible runtime.

Recorded original example: APIKit **1.11.11**, HTTP connector **1.11.1**, artifact SHA-256 **`8fc867428bc2b29ce403ce1f529543a116e875183c78a84771da894ea558f0d5`**. Recalculate before reuse; this is historical provenance, not an invariant.

## 3a. Prepare standalone execution when Studio Checker stops the runtime

This is a conditional development step, not a default change for every installation. Inspect the existing setting without printing the rest of the agent configuration:

```bash
export MULE_AGENT_FILE="$MULE_RT/conf/mule-agent.yml"
rg -n '^[[:space:]]*studioCheckerEnabled:' "$MULE_AGENT_FILE"
```

In the recorded standalone attempt, the agent logged `Studio Checker is running`, then `Stopping runtime` and `Received request to stop runtime`. A later `Mule is up and kicking` banner did not mean the runtime remained alive. If this is the cause in a runtime you own, stop that attempt before changing its configuration. Keep `studioCheckerEnabled: true` when Studio should manage the runtime.

For a deliberately standalone session, preserve the original configuration privately and change only this setting. The following command refuses to replace an existing backup, requires exactly one matching true entry and records both hashes. It prints no configuration contents:

```bash
export MULE_AGENT_BACKUP="$MULE_EVIDENCE_DIR/mule-agent.yml.before"
export MULE_AGENT_CHANGE_RECORD="$MULE_EVIDENCE_DIR/studio-checker-change.json"
python3 - <<'PY'
from pathlib import Path
import hashlib
import json
import os
import re

path = Path(os.environ["MULE_AGENT_FILE"])
backup = Path(os.environ["MULE_AGENT_BACKUP"])
record = Path(os.environ["MULE_AGENT_CHANGE_RECORD"])
original = path.read_bytes()
pattern = rb"(?m)^([ \t]*studioCheckerEnabled:[ \t]*)true([ \t]*(?:#.*)?\r?)$"
if len(re.findall(pattern, original)) != 1:
    raise SystemExit("Expected exactly one true setting; inspect the setting before proceeding.")
if backup.exists() or record.exists():
    raise SystemExit("Backup or record already exists; retain it and choose a new evidence directory.")
changed = re.sub(pattern, rb"\g<1>false\2", original, count=1)
with backup.open("xb") as stream:
    stream.write(original)
backup.chmod(0o600)
metadata = {
    "path": str(path),
    "original_sha256": hashlib.sha256(original).hexdigest(),
    "temporary_sha256": hashlib.sha256(changed).hexdigest(),
    "restore_required": True,
}
with record.open("x") as stream:
    json.dump(metadata, stream, indent=2)
    stream.write("\n")
record.chmod(0o600)
path.write_bytes(changed)
if hashlib.sha256(path.read_bytes()).hexdigest() != metadata["temporary_sha256"]:
    raise SystemExit("Temporary configuration verification failed; retain the backup.")
print("Studio Checker disabled for this standalone session; restoration is required.")
PY
```

If the setting is already false, do not change it or create a false claim that this procedure changed it. If the file or setting is absent, inspect that installation instead of inventing an agent configuration.

The backup may contain sensitive agent settings: keep it only in the private local evidence directory, never in the vault or repository. No license file is involved. Restore this temporary change using section **7a** after the owned runtime has stopped, including when startup or tests fail.

## 4. Start Mule and wait for container readiness

In terminal 1, with the variables from step 1, use the testing-mode command confirmed for this development environment:

```bash
MULE_HOME="$MULE_RT" \
MULE_BASE="$MULE_RT" \
JAVA_HOME="$MULE_JAVA_HOME" \
"$MULE_RT/bin/mule" console -M-Dmule.testingMode \
  2>&1 | tee "$MULE_EVIDENCE_DIR/mule-console.log"
```

Keep the terminal open. A tool-based launcher must allocate a PTY for the console. Do not reuse recorded PID numbers from an earlier run.

For an independently licensed normal runtime invocation, the command is:

```bash
MULE_HOME="$MULE_RT" \
MULE_BASE="$MULE_RT" \
JAVA_HOME="$MULE_JAVA_HOME" \
"$MULE_RT/bin/mule" console
```

Do not silently substitute one mode for the other in a comparison report. Record the mode actually used. The normal command failed license validation in earlier attempts; the testing-mode command succeeded. The launcher can generate `wrapper-additional.conf` from its arguments; no manual wrapper or license editing is needed for these commands.

Look for:

```text
Running Mule in testing mode                 [when that mode was selected]
Version: 4.11.0 Build: 7d33c150                [for the recorded runtime]
Wrapper PID: ...
Java PID: ...
Mule is up and kicking
```

Record the actual version, build, Java version, mode and PIDs. Confirm that the owned process stays alive; inspect subsequent log entries for automatic shutdown, especially `Studio Checker` and `Stopping runtime`. The version banner proves container startup, not successful application deployment. Mule Agent metrics/certificate warnings are not automatically fatal; use the final deployment and listener results.

## 5. Deploy the unchanged JAR

In terminal 2, set the same paths and evidence directory. Choose a deployment name that does not collide with another application:

```bash
ls -la "$MULE_RT/apps"
test ! -e "$MULE_RT/apps/$MULE_DEPLOYMENT_NAME" && \
  test ! -e "$MULE_RT/apps/$MULE_DEPLOYMENT_NAME.jar" && \
  cp -n "$MULE_APP_JAR" "$MULE_RT/apps/$MULE_DEPLOYMENT_NAME.jar"
```

If either destination already exists, inspect the existing deployment instead of overwriting it. The explicit destination name determines the expanded directory and anchor filename.

The hot-deployment watcher normally expands the archive into `apps/<deployment-name>/` and creates `<deployment-name>-anchor.txt`. The archive can be consumed during this process; keep the source JAR and its digest as the immutable input. Never edit the expanded application or generated sources to make a comparison pass.

Monitor in terminal 1, or inspect logs from terminal 2:

```bash
tail -f "$MULE_RT/logs/mule_ee.log"
```

Expected application-level markers for the canonical APIKit example:

```text
APIKit Router 'api-spec-config' started using Parser: AMF
Started app 'mule-test-backend-original'
Message source 'listener' on flow 'api-spec-main' successfully started
```

Inspect the app log as well:

```bash
tail -n 100 "$MULE_RT/logs/$MULE_DEPLOYMENT_NAME.log"
ls -la "$MULE_RT/apps/$MULE_DEPLOYMENT_NAME-anchor.txt"
lsof -nP -iTCP:8080 -sTCP:LISTEN
```

App log names can be configured by the application's logging XML, so verify the actual filename. A container banner, a JAR copied to `apps/`, or a single success-looking log line is insufficient: check the listener and make a real request.

## 6. Verify HTTP behavior and preserve evidence

For the canonical backend:

```bash
curl --silent --show-error --include --http1.1 --noproxy '*' --max-time 20 \
  http://127.0.0.1:8080/api/resources
```

Capture the five baseline cases with response headers and bodies preserved:

```bash
curl -sS -i --http1.1 --noproxy '*' --max-time 20 \
  http://127.0.0.1:8080/api/resources \
  -o "$MULE_EVIDENCE_DIR/01-get-resources.http"

curl -sS -i --http1.1 --noproxy '*' --max-time 20 \
  -X POST http://127.0.0.1:8080/api/resources \
  -H 'Content-Type: application/octet-stream' --data-binary 'hello-binary' \
  -o "$MULE_EVIDENCE_DIR/02-post-binary.http"

curl -sS -i --http1.1 --noproxy '*' --max-time 20 \
  http://127.0.0.1:8080/api/missing \
  -o "$MULE_EVIDENCE_DIR/03-get-missing.http"

curl -sS -i --http1.1 --noproxy '*' --max-time 20 \
  -X POST http://127.0.0.1:8080/api/resources \
  -H 'Content-Type: application/json' --data-binary '{"a":1}' \
  -o "$MULE_EVIDENCE_DIR/04-post-json.http"

curl -sS -i --http1.1 --noproxy '*' --max-time 20 \
  -X PUT http://127.0.0.1:8080/api/resources \
  -H 'Content-Type: application/octet-stream' --data-binary 'x' \
  -o "$MULE_EVIDENCE_DIR/05-put-resources.http"
```

The historical baseline expects **200 / 200 / 404 / 415 / 405**. Record actual results; these expectations are not evidence that a new run passed. Check the handler-selected body and media type as well as the numeric status. The original flow's error handlers set `vars.httpStatus`, which the HTTP Listener reads; no automatic APIKit-to-status mapper is needed.

To test genuinely missing Content-Type, suppress curl's automatic form header explicitly:

```bash
curl -sS -i --http1.1 --noproxy '*' --max-time 20 \
  -X POST http://127.0.0.1:8080/api/resources \
  -H 'Content-Type:' --data-binary '' \
  -o "$MULE_EVIDENCE_DIR/06-no-content-type-empty.http"

curl -sS -i --http1.1 --noproxy '*' --max-time 20 \
  -X POST http://127.0.0.1:8080/api/resources \
  -H 'Content-Type:' --data-binary 'hello-binary' \
  -o "$MULE_EVIDENCE_DIR/07-no-content-type-body.http"
```

For a research-grade comparison, also record UTC timestamps, exact request bytes/headers, artifact and fixture digests, commands and relevant application logs. `curl -i` preserves the response headers and transfer-decoded body; it is not a TCP packet capture. Keep full raw captures private/local; store sanitized excerpts, hashes and locations in AgentWorklog. Normalize only explicitly documented nondeterministic fields such as `execution_time`.

## 7. Undeploy and stop only resources you own

If this procedure created a disposable deployment and the runtime is still running, remove **only its anchor** to request clean undeployment:

```bash
rm -- "$MULE_RT/apps/${MULE_DEPLOYMENT_NAME:?Set the exact deployment name}-anchor.txt"
```

Wait for undeployment completion before reusing its name. The documented hot-deployment mechanism removes the expanded directory after the application terminates. Avoid racing the watcher by deleting the expanded directory manually.

Stop your own foreground console with Ctrl-C in terminal 1. Alternatively:

```bash
MULE_HOME="$MULE_RT" \
MULE_BASE="$MULE_RT" \
JAVA_HOME="$MULE_JAVA_HOME" \
"$MULE_RT/bin/mule" stop
```

If stop reports no process while one still exists, verify the PID from **this run's** banner and process inspection before sending SIGTERM to the wrapper. Never reuse historical PIDs or stop a runtime owned by another task. Confirm the application port is released:

```bash
lsof -nP -iTCP:8080 -sTCP:LISTEN
```

## 7a. Restore the original Studio Checker configuration

Run this only if section 3a changed the setting, after stopping the owned runtime. Use the same private evidence paths. Restoration refuses to overwrite a file changed by another actor and verifies the exact original SHA-256:

```bash
python3 - <<'PY'
from pathlib import Path
import hashlib
import json
import os

path = Path(os.environ["MULE_AGENT_FILE"])
backup = Path(os.environ["MULE_AGENT_BACKUP"])
record = Path(os.environ["MULE_AGENT_CHANGE_RECORD"])
metadata = json.loads(record.read_text())
if str(path) != metadata["path"]:
    raise SystemExit("Runtime path differs from the recorded change; stop and inspect.")
original = backup.read_bytes()
if hashlib.sha256(original).hexdigest() != metadata["original_sha256"]:
    raise SystemExit("Backup hash differs from the recorded original; do not overwrite configuration.")
current_hash = hashlib.sha256(path.read_bytes()).hexdigest()
if current_hash == metadata["original_sha256"]:
    print("Original configuration already restored; hash verified.")
elif current_hash == metadata["temporary_sha256"]:
    path.write_bytes(original)
    if hashlib.sha256(path.read_bytes()).hexdigest() != metadata["original_sha256"]:
        raise SystemExit("Restoration verification failed; retain evidence and investigate.")
    print("Original configuration restored; exact SHA-256 verified.")
else:
    raise SystemExit("Configuration changed during the session; reconcile changes before restoring.")
metadata["restore_required"] = False
record.write_text(json.dumps(metadata, indent=2) + "\n")
PY
```

Record the restoration result in the activity. Retain private backups until the result is verified; share only hashes and sanitized findings. In the completed comparison, original and restored hashes were exactly equal.

## 8. Troubleshooting

| Symptom | Meaning and next check |
| --- | --- |
| `Couldn't validate license key!` | Mule EE validation failed. Wrapper licensing success and a present `.lic` do not establish Mule entitlement. Record the mode, runtime and error; use a valid normal setup or the intended authorized development/testing setup. Do not copy/alter keys. |
| `FileNotFoundException …/conf/wrapper-additional.conf` | Inspect whether the whole `conf/` directory and `wrapper.conf` exist. A previous attempt encountered a missing configuration directory. Select/restore the runtime through its normal installation workflow instead of inventing wrapper files. |
| `Unable to set JVM's stdin: Bad file descriptor` | Console invocation lacked a usable terminal. Retry with an interactive terminal/PTY, keeping other variables unchanged. |
| Runtime starts, then `Studio Checker` logs `Stopping runtime` | The Studio agent's IDE liveness supervision is stopping the standalone process. Follow section 3a only for the intended standalone session, then restore and verify the original agent configuration with section 7a. |
| Missing `wrapper-macosx-*` executable | Runtime wrapper and host architecture do not match. Use the matching Studio runtime/JDK; the recorded combination is Studio's x86_64 JDK17 under Rosetta. |
| Deployment rejects EE components | Check `requiredProduct`, runtime edition and supported versions. Keep the original application unchanged. |
| `Address already in use` | Identify the process owning the configured application port before starting another instance. |
| Container starts, but no application port | Check deployment completion, app/flow errors and listener configuration. Container startup and app readiness are separate. |
| Missing `mule-agent.jks` or metrics-exporter warnings | Check whether these affect the requested application. They occurred alongside successful local startup and are not by themselves proof of deployment failure. |
| APIKit starts, HTTP error body is unexpected | Inspect the actual selected flow handler, payload media type and listener expressions. Do not infer the underlying error solely from HTTP status. |

## Provenance, maintenance and references

On 2026-11-11 the startup command was confirmed against the plugin-bundled **EE 4.11.0 / build 7d33c150**, with **Temurin 17.0.12** and **Tanuki 3.5.51**, using `console -M-Dmule.testingMode`. Stable standalone execution additionally required temporarily setting `studioCheckerEnabled` to false in `conf/mule-agent.yml`. The application then deployed and nine requests were captured on each runtime. The agent file was restored to its exact original hash after stopping the owned process. Earlier normal-mode invocations failed license validation; a separate attempt lacked `conf/`. These are distinct observations, not contradictory universal rules about runtime directories.

The previous guide's blanket prohibition on starting a plugin-bundled runtime and its treatment of Tanuki `#include` as a comment are superseded by this revision. Do not assume that presence of a Studio runtime constitutes production license clearance. Never redistribute runtime binaries or license material with evidence.

Official documentation, retrieved via Context7 from the current indexed v4.13 docs; the local successful startup above is separately pinned to 4.11.0:

- [Set Mule JVM system properties](https://docs.mulesoft.com/mule-runtime/4.13/mule-app-properties-system): `-M-D` syntax.
- [Package a Mule application](https://docs.mulesoft.com/mule-runtime/4.13/package-a-mule-application): `mvn clean package` and `target/` deployable.
- [On-premises deployment and undeployment](https://docs.mulesoft.com/mule-runtime/4.13/deploy-on-premises): application archive deployment and anchor-file undeployment.

Related local records:

- `AgentWorklog/musek/Activities/2026-11-11-mulesoft-startup-guide-refresh` — documentation update and checks.
- `AgentWorklog/_research/2026-11-09-mule-ee-vs-muse-http-comparison` — historical baseline.
- `AgentWorklog/_research/2026-11-11-apikit-mule-ee-http-parity-execution` — newer comparison, provenance and runtime-attempt history; consult its current status.
- `AgentWorklog/musek/Specs/2026-11-11-apikit-mule-ee-http-parity-handoff-spec` — complete comparison acceptance criteria.
