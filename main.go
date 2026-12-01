package main

import "fmt"
import "lbry/daemon/auth"
import "lbry/daemon/blob"
import "lbry/daemon/dht"
import "lbry/daemon/peer"
import "lbry/daemon/settings"
import "lbry/daemon/stream"
import "lbry/daemon/reflector"
import "lbry/daemon/rpc"
import "lbry/daemon/wallet"
import "net"
import "path/filepath"
import "strconv"
import "sync"

var wg sync.WaitGroup

func main() {
	config := settings.InitializeConfiguration()

	authManager := &auth.AuthManager{}
	blobDirectory, err := blob.DefaultDirectory()
	if err != nil {
		fmt.Println("Cannot find the blob directory:", err)
		return
	}

	// The node keeps its ID across restarts. Without a usable file it still runs, with a new ID each time.
	nodeID, err := dht.LoadNodeID(filepath.Join(filepath.Dir(blobDirectory), "dht_node_id"))
	var node *dht.Node
	if err != nil {
		fmt.Println("Cannot save the DHT node ID:", err)
		node, _ = dht.NewNode(4444)
	} else {
		node, _ = dht.NewNodeWithID(4444, nodeID)
	}

	blobManager := blob.NewBlobManager(blobDirectory, 0)
	err = blobManager.Load()
	if err != nil {
		fmt.Println("Cannot open the blob directory:", err)
		return
	}
	walletManager := &wallet.WalletManager{}

	rpcServer := rpc.CreateServer(config, authManager, blobManager, node, walletManager)
	contentServer := stream.CreateServer(blobManager)
	reflectorServer := reflector.CreateServer(blobManager)
	peerServer := peer.CreateServer(blobManager)

	runningServers := 0

	if node != nil {
		wg.Go(func() {
			fmt.Println("Starting DHT server on port 4444.")
			// node.TCPPort = 5567
			node.Start()
		})
		runningServers++
	}

	if rpcServer != nil {
		wg.Go(func() {
			fmt.Println("Starting RPC server on port 5279.")
			listener, err := getTCPListener("", 5279)
			if err != nil {
				fmt.Println("Error when getting TCP listener.")
				return
			}
			defer listener.Close()
			rpcServer.StartServer(listener)
		})
		runningServers++
	}

	if contentServer != nil {
		wg.Go(func() {
			fmt.Println("Starting content server on port 5280.")
			listener, err := getTCPListener("", 5280)
			if err != nil {
				fmt.Println("Error when getting TCP listener.")
				return
			}
			defer listener.Close()
			contentServer.StartServer(listener)
		})
		runningServers++
	}

	if reflectorServer != nil {
		wg.Go(func() {
			fmt.Println("Starting reflector server on port 5566.")
			listener, err := getTCPListener("", 5566)
			if err != nil {
				fmt.Println("Error when getting TCP listener.")
				return
			}
			defer listener.Close()
			reflectorServer.StartServer(listener)
		})
		runningServers++
	}

	if peerServer != nil {
		wg.Go(func() {
			fmt.Println("Starting peer server on port 5567.")
			listener, err := getTCPListener("", 5567)
			if err != nil {
				fmt.Println("Error when getting TCP listener.")
				return
			}
			defer listener.Close()
			peerServer.StartServer(listener)
		})
		runningServers++
	}

	if runningServers == 0 {
		fmt.Println("No servers running. Exiting.")
	}

	wg.Wait()

	if runningServers != 0 {
		fmt.Println("All servers have stopped.")
	}
}

func getTCPListener(hostname string, port int) (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort(hostname, strconv.Itoa(port)))
}
