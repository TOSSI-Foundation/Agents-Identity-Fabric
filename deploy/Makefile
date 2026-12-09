# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
#
# Agent Identity Fabric. Run from this folder; every setting is in vars/aif.yml.
#   make install   install the whole stack (run again after changing vars/aif.yml)
#   make status    check that every part is up
#   make remove    remove everything the install made

export PATH := $(PATH):$(HOME)/.local/bin
PLAY := ansible-playbook aif.yml

.PHONY: help install status remove

help:
	@sed -n '4,7p' Makefile | sed 's/^# \{0,1\}//'

install:
	$(PLAY) --tags install

status:
	$(PLAY) --tags verify

remove:
	$(PLAY) --tags remove
