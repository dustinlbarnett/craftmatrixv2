#!/bin/sh
# Builds craftmatrix-protect.jar. Run this after every change in src/.
exec "$(dirname "$0")/../lobby/build.sh" protect ProtectTest
