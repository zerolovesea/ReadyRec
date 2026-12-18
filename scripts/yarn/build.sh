#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
mkdir -p scripts/yarn/classes
"$JAVA_HOME/bin/javac" -source 8 -target 8 -encoding UTF-8 -cp "$SPARK_HOME/jars/*" \
    -d scripts/yarn/classes warehouse/yarn/*.java
