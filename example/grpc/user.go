package grpc

import (
	"context"

	"github.com/awbuana/featuretag/example/service"
	"github.com/awbuana/featuretag/example/store"
)

type UserServer struct {
	users *service.UserService
}

func NewUserServer(users *service.UserService) *UserServer {
	return &UserServer{users: users}
}

// RegisterUser handles /user.v1.UserService/RegisterUser.
//
//featuretag:user // USER-10
func (s *UserServer) RegisterUser(ctx context.Context, req *RegisterUserRequest) (*UserReply, error) {
	u, err := s.users.Register(ctx, req.Email, req.Name)
	if err != nil {
		return nil, err
	}
	return userReply(u), nil
}

// GetUser handles /user.v1.UserService/GetUser.
//
//featuretag:user // USER-11
func (s *UserServer) GetUser(ctx context.Context, req *GetUserRequest) (*UserReply, error) {
	u, err := s.users.Get(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	return userReply(u), nil
}

func userReply(u *store.User) *UserReply {
	return &UserReply{ID: u.ID, Email: u.Email, Name: u.Name}
}
