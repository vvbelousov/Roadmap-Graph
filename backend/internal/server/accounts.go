package server

import (
	"encoding/json"
	"fmt"
	"os"

	"golang.org/x/crypto/bcrypt"
)

func loadUsers(path string) (map[string][]byte, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read ROADMAP_USERS_FILE: %w", err)
	}
	var entries map[string]string
	if json.Unmarshal(raw, &entries) != nil || len(entries) == 0 {
		return nil, fmt.Errorf("ROADMAP_USERS_FILE must contain a JSON object mapping usernames to bcrypt password hashes")
	}
	users := make(map[string][]byte, len(entries))
	for name, encoded := range entries {
		hash := []byte(encoded)
		cost, err := bcrypt.Cost(hash)
		if name == "system" || name == "shared" || len(name) > 64 || !slugRE.MatchString(name) ||
			err != nil || cost != bcrypt.DefaultCost {
			return nil, fmt.Errorf("invalid account name or bcrypt cost in ROADMAP_USERS_FILE")
		}
		users[name] = hash
	}
	return users, nil
}
