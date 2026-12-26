cmake_minimum_required(VERSION 3.21)
project(sdr-nanny-app LANGUAGES C CXX RC)
set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_AUTOMOC ON)
if(NOT CMAKE_BUILD_TYPE)
  set(CMAKE_BUILD_TYPE Release)
endif()
find_package(Qt6 6.8 REQUIRED COMPONENTS Widgets Network Test)
add_compile_options(-Wall -Wextra)

add_library(window STATIC engine.cpp engine.h theme.cpp theme.h widgets.cpp widgets.h overview.cpp overview.h
  settingspage.cpp settingspage.h devicespage.cpp devicespage.h worldmap.cpp worldmap.h mappage.cpp mappage.h aetherpage.cpp aetherpage.h updater.cpp updater.h
  mainwindow.cpp mainwindow.h)
target_link_libraries(window PUBLIC Qt6::Widgets)

qt_add_resources(window "world" PREFIX "/" FILES world.bin logo.png aether.png aether.json)

add_executable(sdr-nanny WIN32 main.cpp app.rc)
target_link_libraries(sdr-nanny PRIVATE window Qt6::Network)

add_executable(test_app test_app.cpp)
target_link_libraries(test_app PRIVATE window Qt6::Test Qt6::Network)

# The library of the Airspy HF+ for the engine, which loads it at run time. Without libusb everything else still works.
find_path(LIBUSB_INCLUDE libusb.h PATH_SUFFIXES libusb-1.0)
find_library(LIBUSB_LIBRARY NAMES usb-1.0)
if(LIBUSB_INCLUDE AND LIBUSB_LIBRARY)
  add_library(airspyhf SHARED airspyhf/airspyhf.c airspyhf/iqbalancer.c)
  set_target_properties(airspyhf PROPERTIES PREFIX "" C_STANDARD 99)
  target_include_directories(airspyhf PRIVATE ${LIBUSB_INCLUDE})
  target_compile_options(airspyhf PRIVATE -w)
  target_link_options(airspyhf PRIVATE -static-libgcc)
  target_link_libraries(airspyhf PRIVATE ${LIBUSB_LIBRARY} -Wl,-Bstatic winpthread -Wl,-Bdynamic)
else()
  message(WARNING "libusb is missing (pacman -S mingw-w64-ucrt-x86_64-libusb): airspyhf.dll is not built")
endif()
