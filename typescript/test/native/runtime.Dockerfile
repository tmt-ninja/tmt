# Verification tooling only. The product receives a separate empty PATH.
FROM node:26.14.0-alpine@sha256:0b8e30cad39525bc7475b098af04fae90f37a981945a51bc129288087ec9129f
RUN apk add --no-cache binutils
WORKDIR /verification
COPY typescript/scripts/native-runtime-proof.mjs typescript/scripts/native-database-layout.mjs typescript/scripts/verify-native-runtime.mjs typescript/scripts/packed-command.mjs typescript/scripts/
COPY typescript/test/support/performance-contract.mjs typescript/test/support/performance-contract.mjs
COPY skills/tmt/SKILL.md skills/tmt/SKILL.md
COPY skills/tmt-inbox/SKILL.md skills/tmt-inbox/SKILL.md
ENTRYPOINT ["node", "typescript/scripts/verify-native-runtime.mjs"]
