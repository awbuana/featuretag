// Package service holds the business logic. It only talks to storage through
// the store interfaces, which is why the impact tool needs a call graph that
// resolves interface calls.
package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/awbuana/featuretag/example/store"
)

type UserService struct {
	users store.UserStore
}

func NewUserService(users store.UserStore) *UserService {
	return &UserService{users: users}
}

func (s *UserService) Register(ctx context.Context, email, name string) (*store.User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if !strings.Contains(email, "@") {
		return nil, fmt.Errorf("invalid email %q", email)
	}
	u := &store.User{Email: email, Name: name}
	if err := s.users.CreateUser(ctx, u); err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	return u, nil
}

func (s *UserService) Get(ctx context.Context, id int64) (*store.User, error) {
	return s.users.GetUser(ctx, id)
}
