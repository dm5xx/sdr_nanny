cmake_minimum_required(VERSION 3.21)
project(sdr-nanny-app LANGUAGES CXX RC)
set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_AUTOMOC ON)
if(NOT CMAKE_BUILD_TYPE)
  set(CMAKE_BUILD_TYPE Release)
endif()
find_package(Qt6 REQUIRED COMPONENTS Widgets Network Test)
add_compile_options(-Wall -Wextra)

add_library(window STATIC engine.cpp engine.h theme.cpp theme.h widgets.cpp widgets.h overview.cpp overview.h
  settingspage.cpp settingspage.h mainwindow.cpp mainwindow.h)
target_link_libraries(window PUBLIC Qt6::Widgets)

add_executable(sdr-nanny WIN32 main.cpp app.rc)
target_link_libraries(sdr-nanny PRIVATE window Qt6::Network)

add_executable(test_app test_app.cpp)
target_link_libraries(test_app PRIVATE window Qt6::Test Qt6::Network)
