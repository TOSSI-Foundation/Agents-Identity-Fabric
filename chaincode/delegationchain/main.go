package main

import (
	"log"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

func main() {
	cc, err := contractapi.NewChaincode(&DelegationChainContract{})
	if err != nil {
		log.Panicf("Error creating DelegationChain chaincode: %v", err)
	}
	if err := cc.Start(); err != nil {
		log.Panicf("Error starting DelegationChain chaincode: %v", err)
	}
}
