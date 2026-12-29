# config/routes.rb - frozen synthetic legacy snapshot (not executed)
Rails.application.routes.draw do
  resources :encounters, only: [:show, :update] do
    resource :triage, only: [:update]
    resources :orders, only: [:create, :update]
    post :green_channel, to: "encounters#green_channel"
    post :transfer, to: "encounters#transfer"
  end
  resources :patients, only: [:show]
  resources :critical_values, only: [:create]
  get "/export", to: "exports#show"
end
