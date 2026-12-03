// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

func main() {
	cc, err := contractapi.NewChaincode(&RevocationMgrContract{})
	if err != nil {
		log.Panicf("Error creating RevocationMgr chaincode: %v", err)
	}
	if err := cc.Start(); err != nil {
		log.Panicf("Error starting RevocationMgr chaincode: %v", err)
	}
}
